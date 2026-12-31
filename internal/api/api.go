// Package api is the Let's Plan Soccer HTTP interface. Only the site calls
// it, with signed requests (ADR 0006); the site turns its answers into screens
// and serves Session links and Member links to calendar apps.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/CraigDevJohnson/soccer/internal/calendar"
	"github.com/CraigDevJohnson/soccer/internal/lastknown"
	"github.com/CraigDevJohnson/soccer/internal/league"
	"github.com/CraigDevJohnson/soccer/internal/link"
	"github.com/CraigDevJohnson/soccer/internal/next"
	"github.com/CraigDevJohnson/soccer/internal/schedule"
)

// Handler serves the Visitor flow, and the calendar behind each Member link.
type Handler struct {
	Teams     league.Teams
	Directory league.Directory
	// Divisions supplies game lengths and Session notices. The deadline
	// bounds upstream reads. A cache can still return fresh entries after
	// it expires. With nil, games last 45 minutes and links have no notices.
	Divisions league.DivisionSeasons
	// League says whether the league's schedule service is answering.
	League LeagueStatus
	// LastKnown supplies games for GET /teams/{teamID}?last_known=true while
	// the league is down. No calendar route may use it. With nil there are none.
	LastKnown LastKnownGames
	// Next finds the Team that carries a Team on into the next Session.
	Next NextFinder
	// LinkBaseURL, when set, is the public address Session link tokens are
	// appended to, such as "https://craigdevjohnson.com/soccer/link/". The
	// end-of-Session notice links to the page above it, "/soccer".
	LinkBaseURL string
	Log         *slog.Logger
	Now         func() time.Time
}

// LeagueStatus reports whether the league is answering, as league.Client
// does.
type LeagueStatus interface {
	Answering(ctx context.Context) (bool, error)
}

// requestDeadline is shorter than the 7 seconds the site waits, so that when
// the league hangs the site still gets this backend's league_unavailable and
// does not take the backend itself to be down.
const requestDeadline = 6 * time.Second

// lastKnownAfter is how long a request that takes last known games waits for
// the league before it also starts reading them, so that a league that hangs
// until the deadline leaves them ready.
const lastKnownAfter = requestDeadline - 1500*time.Millisecond

// LastKnownGames finds the games a Team had when the archive last checked, as
// lastknown.Games does.
type LastKnownGames interface {
	Team(ctx context.Context, teamID string, now time.Time) (lastknown.Team, error)
}

// NextFinder finds a Team's next Session, as next.Resolver does, reading the
// Team itself from src.
type NextFinder interface {
	Find(ctx context.Context, src league.Teams, teamID string) (next.Result, error)
}

// Router returns the routes with logging, recovery and a request timeout.
func (h *Handler) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(requestLogger(h.Log))
	r.Use(h.recoverer)
	r.Use(deadline(requestDeadline))
	r.Use(middleware.GetHead)

	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such route")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed on this route")
	})

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r.Get("/league", h.leagueStatus)
	r.Get("/teams", h.searchTeams)
	r.Get("/teams/{teamID}", h.team)
	r.Get("/teams/{teamID}/next", h.nextSession)
	r.Get("/divisions", h.divisions)
	r.Get("/divisions/{divisionID}/teams", h.divisionTeams)
	r.Get("/schedule", h.schedule)
	r.Post("/calendar", h.download)
	r.Post("/links", h.createLink)
	r.Get("/links/{token}", h.serveLink)
	r.Post("/feeds", h.feed)
	r.Post("/events", h.googleEvents)
	return r
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// GET /league: whether the league is answering, for the page to warn before
// anyone looks a Team up. An outage is this route's answer and not a failed
// lookup, so it writes no league_unavailable line.
func (h *Handler) leagueStatus(w http.ResponseWriter, r *http.Request) {
	answering, err := h.League.Answering(r.Context())
	if err != nil {
		h.leagueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"answering": answering})
}

// GET /teams?q=rovers
func (h *Handler) searchTeams(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 {
		writeError(w, http.StatusBadRequest, "bad_request", "search needs at least 2 characters")
		return
	}
	if len(q) > 100 {
		writeError(w, http.StatusBadRequest, "bad_request", "search is too long")
		return
	}
	teams, err := h.Directory.SearchTeams(r.Context(), q)
	if err != nil {
		h.leagueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"teams": nonNil(teams)})
}

// GET /teams/{teamID} is the only route with a Team's own result, and with
// ?last_known=true the only one that may answer from the archive.
func (h *Handler) team(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "teamID")
	if h.LastKnown != nil && r.URL.Query().Get("last_known") == "true" {
		h.teamOrLastKnown(w, r, id)
		return
	}
	s, ok := h.wholeSchedule(w, r, h.Teams, []string{id})
	if !ok {
		return
	}
	h.writeTeam(w, r, s)
}

func (h *Handler) writeTeam(w http.ResponseWriter, r *http.Request, s schedule.Schedule) {
	h.setGameEnds(r.Context(), s.Games)
	for i := range s.Games {
		g := &s.Games[i]
		g.TeamResult = g.ResultForTeam()
	}
	writeJSON(w, http.StatusOK, s)
}

// lastKnownSchedule is a Team's games from the archive. The time they were
// checked is what tells this answer from the league's own.
type lastKnownSchedule struct {
	schedule.Schedule
	LastKnown struct {
		CheckedAt time.Time `json:"checked_at"`
	} `json:"last_known"`
}

// teamOrLastKnown prefers the league, and answers from the archive only when
// the league fails.
func (h *Handler) teamOrLastKnown(w http.ResponseWriter, r *http.Request, id string) {
	read := sync.OnceValues(func() (lastKnownSchedule, error) { return h.lastKnown(r.Context(), id) })
	early := time.AfterFunc(lastKnownAfter, func() {
		// A panic here would take the whole process down. The read below
		// panics again, where the request's recoverer sees it.
		defer func() { _ = recover() }()
		_, _ = read()
	})
	s, err := schedule.Combine(r.Context(), h.Teams, []string{id}, h.now())
	early.Stop()
	if err == nil {
		h.writeTeam(w, r, s)
		return
	}
	if !errors.Is(err, league.ErrUnavailable) {
		h.scheduleError(w, err)
		return
	}
	known, knownErr := read()
	if knownErr != nil {
		if !errors.Is(knownErr, lastknown.ErrNone) && !errors.Is(knownErr, context.Canceled) {
			h.Log.Warn("last_known_unavailable", "err", knownErr)
		}
		h.scheduleError(w, err)
		return
	}
	// The league still failed this request, so the metric still counts it.
	h.Log.Warn("league_unavailable", "err", err)
	writeJSON(w, http.StatusOK, known)
}

func (h *Handler) lastKnown(ctx context.Context, id string) (lastKnownSchedule, error) {
	var answer lastKnownSchedule
	id, err := league.ValidTeamID(id)
	if err != nil {
		return answer, err
	}
	// One time for both, or a game or a check could pass its limit between.
	now := h.now()
	team, err := h.LastKnown.Team(ctx, id, now)
	if err != nil {
		return answer, err
	}
	answer.Schedule, err = schedule.Combine(ctx, archived{team.Team}, []string{id}, now)
	if team.GameLength > 0 {
		for i, g := range answer.Games {
			answer.Games[i].End = g.Start.Add(team.GameLength)
		}
	}
	answer.LastKnown.CheckedAt = team.CheckedAt
	return answer, err
}

// archived hands schedule.Combine a Team already read from the archive.
type archived struct{ team league.Team }

func (a archived) Team(context.Context, string) (league.Team, error) { return a.team, nil }

// GET /teams/{teamID}/next: the Team in the next Session with this Team's
// name and coach, or the Teams for the person to choose from.
func (h *Handler) nextSession(w http.ResponseWriter, r *http.Request) {
	id, err := league.ValidTeamID(chi.URLParam(r, "teamID"))
	if err != nil {
		h.scheduleError(w, &schedule.InvalidError{Reasons: []string{err.Error()}})
		return
	}
	res, err := h.Next.Find(r.Context(), h.Teams, id)
	if err != nil {
		h.leagueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// GET /schedule?team=123456&team=654321: several Teams combined.
func (h *Handler) schedule(w http.ResponseWriter, r *http.Request) {
	ids, err := schedule.NormalizeTeamIDs(r.URL.Query()["team"], schedule.MaxTeams)
	if err != nil {
		h.scheduleError(w, err)
		return
	}
	s, err := schedule.Combine(r.Context(), h.Teams, ids, h.now())
	if err != nil {
		h.scheduleError(w, err)
		return
	}
	h.setGameEnds(r.Context(), s.Games)
	writeJSON(w, http.StatusOK, s)
}

// GET /divisions: the divisions at the Facility.
func (h *Handler) divisions(w http.ResponseWriter, r *http.Request) {
	ds, err := h.Directory.Divisions(r.Context())
	if err != nil {
		h.leagueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"divisions": nonNil(ds)})
}

// GET /divisions/{divisionID}/teams
func (h *Handler) divisionTeams(w http.ResponseWriter, r *http.Request) {
	teams, err := h.Directory.DivisionTeams(r.Context(), chi.URLParam(r, "divisionID"))
	if err != nil {
		h.leagueError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"teams": nonNil(teams)})
}

// choice is the body of POST /calendar and POST /links: the Teams, and the
// games the person changed from the default (remaining games ticked).
type choice struct {
	TeamIDs  []string `json:"team_ids"`
	Excluded []string `json:"excluded"`
	Included []string `json:"included"`
	// Since is the as_of of the schedule the person ticked from; games
	// starting at or after it are the default. Defaults to now.
	Since *time.Time `json:"since"`
}

func (h *Handler) readChoice(w http.ResponseWriter, r *http.Request) (schedule.Selection, bool) {
	var c choice
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	err := dec.Decode(&c)
	if err == nil && dec.Decode(&struct{}{}) != io.EOF {
		err = errors.New("trailing data")
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "body is too large")
		return schedule.Selection{}, false
	case err != nil:
		writeError(w, http.StatusBadRequest, "bad_request", "body must be JSON with team_ids, excluded and included")
		return schedule.Selection{}, false
	}
	return schedule.Selection{
		TeamIDs:  c.TeamIDs,
		Excluded: c.Excluded,
		Included: c.Included,
		Since:    since(c.Since, h.now()),
	}, true
}

// POST /calendar returns the chosen games as a file. Like POST /events, it
// accepts up to schedule.MaxMemberTeams Team IDs. The site limits downloads
// and Add to ten Teams. Daily updates use POST /feeds.
func (h *Handler) download(w http.ResponseWriter, r *http.Request) {
	sel, ok := h.readChoice(w, r)
	if !ok {
		return
	}
	// A file missing one Team's games would look complete to the person.
	s, ok := h.wholeSchedule(w, r, h.Teams, sel.TeamIDs)
	if !ok {
		return
	}
	chosen := sel.Chosen(s.Games)
	h.setGameEnds(r.Context(), chosen)
	body, err := calendar.Write(calendar.Calendar{Name: teamsCalendarName(s), Events: calendarEvents(chosen)}, h.now())
	if err != nil {
		h.Log.Error("render calendar", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "could not build the calendar")
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, calendar.Filename(teamNames(s))))
	_, _ = w.Write([]byte(body))
}

// POST /events: the chosen games as Google Calendar event bodies, for the
// site to write into a Member's Google calendar when they press Add. It
// takes POST /calendar's body and, like it, refuses rather than leave a
// Team's games out. No Google token ever reaches this backend.
func (h *Handler) googleEvents(w http.ResponseWriter, r *http.Request) {
	sel, ok := h.readChoice(w, r)
	if !ok {
		return
	}
	s, ok := h.wholeSchedule(w, r, h.Teams, sel.TeamIDs)
	if !ok {
		return
	}
	chosen := sel.Chosen(s.Games)
	h.setGameEnds(r.Context(), chosen)
	writeJSON(w, http.StatusOK, map[string]any{"events": calendar.GoogleEvents(calendarEvents(chosen))})
}

// POST /links: a Session link for the chosen games. The Teams are read first
// so that a link is never handed out for Team IDs that do not exist.
func (h *Handler) createLink(w http.ResponseWriter, r *http.Request) {
	sel, ok := h.readChoice(w, r)
	if !ok {
		return
	}
	// Counted before the Teams are read: Team IDs the league does not know
	// are left out of the link, and could bring a longer list under the cap.
	ids, err := schedule.NormalizeTeamIDs(sel.TeamIDs, schedule.MaxTeams)
	if err != nil {
		h.scheduleError(w, err)
		return
	}
	// A Team the league failed to answer for would be dropped from the link
	// for good, so the link waits until the league answers for every Team.
	s, ok := h.wholeSchedule(w, r, h.Teams, ids)
	if !ok {
		return
	}
	sel.TeamIDs = s.TeamIDs()
	token, err := link.Encode(sel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	resp := map[string]any{"token": token, "teams": s.Teams, "failed": s.Failed}
	if h.LinkBaseURL != "" {
		resp["url"] = h.LinkBaseURL + token + ".ics"
	}
	writeJSON(w, http.StatusCreated, resp)
}

// GET /links/{token}: what a calendar app fetches. It reads the Teams afresh
// each time, so changed times and newly posted games come through, and adds
// a notice for each Team whose Session is over.
func (h *Handler) serveLink(w http.ResponseWriter, r *http.Request) {
	sel, err := link.Decode(strings.TrimSuffix(chi.URLParam(r, "token"), ".ics"))
	if err != nil {
		writeError(w, http.StatusNotFound, "invalid_link", "this calendar link is not valid")
		return
	}
	// A 200 missing one Team's games would make the calendar app drop them;
	// a 503 makes it keep its last full copy. Only when the league says every
	// Team ID is gone (the Session is over) is an empty calendar right.
	s, ok := h.wholeSchedule(w, r, h.Teams, sel.TeamIDs)
	if !ok {
		return
	}
	body, _, err := h.renderWithNotices(r.Context(), s, sel, teamsCalendarName(s), sel.TeamIDs, false)
	if err != nil {
		h.Log.Error("render calendar", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "could not build the calendar")
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=900")
	_, _ = w.Write([]byte(body))
}

// wholeSchedule reads every Team from src or answers the error itself: a
// Schedule comes back only when the league answered for all of them, so no
// caller hands out a file or a link with one Team's games silently missing.
// On what a calendar app fetches, /links/{token} and /feeds, Team IDs the
// league no longer knows give an empty Schedule, because the Session is over
// and the app should show nothing.
func (h *Handler) wholeSchedule(w http.ResponseWriter, r *http.Request, src league.Teams, ids []string) (schedule.Schedule, bool) {
	s, err := schedule.Combine(r.Context(), src, ids, h.now())
	switch {
	case errors.Is(err, schedule.ErrNoTeams) && fetchedByCalendarApps(r):
		return s, true
	case err != nil:
		h.scheduleError(w, err)
		return s, false
	case s.Unavailable():
		h.leagueError(w, league.ErrUnavailable)
		return s, false
	}
	return s, true
}

// fetchedByCalendarApps reports whether r is on a route whose answer a
// calendar app fetches again and again, where an empty calendar is right
// once every Team's Session is over.
func fetchedByCalendarApps(r *http.Request) bool {
	switch chi.RouteContext(r.Context()).RoutePattern() {
	case "/links/{token}", "/feeds":
		return true
	}
	return false
}

func calendarEvents(chosen []schedule.Game) []calendar.Event {
	events := make([]calendar.Event, len(chosen))
	for i, g := range chosen {
		events[i] = calendar.Event{
			GameID: g.ID, Start: g.Start, End: g.End, Field: g.Field,
			Home: g.Home, Away: g.Away, Result: g.Result,
			TeamIsAway: g.Side == schedule.Away,
		}
	}
	return events
}

// teamsCalendarName names a download or a Session link after its Teams,
// such as "ROVERS + KICKERS".
func teamsCalendarName(s schedule.Schedule) string {
	if name := calendar.Name(teamNames(s)); name != "" {
		return name
	}
	return "Soccer"
}

func teamNames(s schedule.Schedule) []string {
	names := make([]string, len(s.Teams))
	for i, t := range s.Teams {
		names[i] = t.Name
	}
	return names
}

func (h *Handler) scheduleError(w http.ResponseWriter, err error) {
	var invalid *schedule.InvalidError
	switch {
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code": "invalid_team_id", "message": "check the team IDs", "details": invalid.Reasons,
		})
	case errors.Is(err, schedule.ErrNoTeams):
		writeError(w, http.StatusNotFound, "team_not_found", "no team has that team ID")
	default:
		h.leagueError(w, err)
	}
}

func (h *Handler) leagueError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		// The caller went away; not an outage, so no alert line.
		writeError(w, http.StatusServiceUnavailable, "canceled", "request canceled")
	case errors.Is(err, league.ErrTeamNotFound):
		writeError(w, http.StatusNotFound, "team_not_found", "no team has that team ID")
	case errors.Is(err, league.ErrUnavailable):
		// A distinct line, so a metric can count the requests the league failed.
		h.Log.Warn("league_unavailable", "err", err)
		writeError(w, http.StatusServiceUnavailable, "league_unavailable", "the league's schedule service is not answering")
	default:
		h.Log.Error("unexpected", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"code": code, "message": message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// requestLogger writes one line per request. It logs the route pattern, not
// the path, so link tokens and search terms stay out of the logs; the user
// agent on /links/{token} says which calendar app fetched a link, and the
// route of each POST says which output a person chose.
func requestLogger(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			route := ""
			if rc := chi.RouteContext(r.Context()); rc != nil {
				route = rc.RoutePattern()
			}
			log.Info("request",
				"method", r.Method,
				"route", route,
				"status", ww.Status(),
				"bytes", ww.BytesWritten(),
				"ms", time.Since(start).Milliseconds(),
				"ua", r.UserAgent(),
			)
		})
	}
}

// recoverer turns a panic into the usual JSON 500.
func (h *Handler) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				h.Log.Error("panic", "err", v, "route", chi.RouteContext(r.Context()).RoutePattern())
				writeError(w, http.StatusInternalServerError, "internal", "something went wrong")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// since uses the screen's as_of when given, never later than now, so time
// spent on the page cannot drop a game that was ticked by default.
func since(asOf *time.Time, now time.Time) time.Time {
	if asOf == nil || asOf.IsZero() || asOf.After(now) {
		return now.Truncate(time.Second)
	}
	return asOf.Truncate(time.Second)
}

// deadline cancels the request context without writing a 504, so the handler
// can report a league timeout as 503. The Function URL invokes Lambda directly.
// The function has a 10-second timeout (infra/lambda.tf).
func deadline(d time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
