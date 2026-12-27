package api

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/CraigDevJohnson/soccer/internal/calendar"
	"github.com/CraigDevJohnson/soccer/internal/league"
	"github.com/CraigDevJohnson/soccer/internal/schedule"
)

// quietAfter is how long after a Team's last game, with nothing new posted,
// its Session counts as over even though the league lists fewer games than
// the division plays. Divisions play weekly, so a week and a day without a
// game is the end.
const quietAfter = 8 * 24 * time.Hour

// The Lobby stops waiting a second before the backend deadline. Leave
// another second to write the calendar if the league is slow.
const (
	divisionBudget   = 3 * time.Second
	divisionHeadroom = 2 * time.Second
)

type divisionFacts struct {
	found  map[string]league.DivisionSeason
	failed map[string]error
}

func (d divisionFacts) setEnds(games []schedule.Game) {
	for i, g := range games {
		if length := d.found[g.DivisionID].GameLength; length > 0 {
			games[i].End = g.Start.Add(length)
		}
	}
}

func (h *Handler) setGameEnds(ctx context.Context, games []schedule.Game, checks ...noticeCheck) divisionFacts {
	if h.Divisions == nil {
		return divisionFacts{}
	}
	var ids []string
	add := func(id string) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, g := range games {
		add(g.DivisionID)
	}
	for _, c := range checks {
		add(c.team.Division.ID)
		for _, g := range c.games {
			add(g.DivisionID)
		}
	}
	if len(ids) == 0 {
		return divisionFacts{}
	}
	facts := h.lookUpDivisions(ctx, ids)
	facts.setEnds(games)
	for _, c := range checks {
		facts.setEnds(c.games)
	}
	return facts
}

type noticeCheck struct {
	team  schedule.Team
	games []schedule.Game
}

func noticeCandidates(s schedule.Schedule, ids []string) (after []string, checks []noticeCheck) {
	for _, id := range ids {
		i := slices.IndexFunc(s.Teams, func(t schedule.Team) bool { return t.ID == id })
		if i < 0 || !laterInLink(s.Teams[i], s.Teams) {
			after = append(after, id)
		}
	}
	for _, t := range s.Teams {
		t.Division.ID = strings.TrimSpace(t.Division.ID)
		if t.HasPendingGame || t.Division.ID == "" || !slices.Contains(after, t.ID) {
			continue
		}
		var games []schedule.Game
		for _, g := range s.Games {
			if !slices.Contains(g.TeamIDs, t.ID) {
				continue
			}
			if g.Remaining {
				games = nil
				break
			}
			games = append(games, g)
		}
		if len(games) > 0 {
			checks = append(checks, noticeCheck{team: t, games: games})
		}
	}
	return after, checks
}

func (h *Handler) renderWithNotices(ctx context.Context, s schedule.Schedule, sel schedule.Selection, name string, ids []string, member bool) (string, []calendar.Event, error) {
	page := h.soccerPage()
	var after []string
	var checks []noticeCheck
	if page != "" && h.Divisions != nil {
		after, checks = noticeCandidates(s, ids)
	}
	chosen := sel.Chosen(s.Games)
	facts := h.setGameEnds(ctx, chosen, checks...)
	now := h.now()
	var notices []calendar.Notice
	if len(checks) > 0 && ctx.Err() == nil {
		nextURL := page + "?" + url.Values{"after": after}.Encode()
		notices = h.sessionNotices(checks, facts, nextURL, member, now)
	}
	events := calendarEvents(chosen)
	body, err := calendar.Write(calendar.Calendar{Name: name, Events: events, Notices: notices}, now)
	return body, events, err
}

func (h *Handler) sessionNotices(checks []noticeCheck, divisions divisionFacts, nextURL string, member bool, now time.Time) []calendar.Notice {
	var notices []calendar.Notice
	for _, c := range checks {
		t := c.team
		id := t.Division.ID
		ds, ok := divisions.found[id]
		if !ok {
			if err := divisions.failed[id]; err != nil && allPast(c.games, now) {
				h.Log.Warn("session_over_check_failed", "division", id, "err", err)
				delete(divisions.failed, id)
			}
			continue
		}
		day, over := sessionOver(c.games, ds, now)
		if !over {
			continue
		}
		name := strings.TrimSpace(t.Name)
		description := fmt.Sprintf("%s has played its last game of this Session, so this calendar won't get next Session's games. "+
			"Get next Session's calendar from Let's Plan Soccer: %s", name, nextURL)
		if member {
			description = fmt.Sprintf("%s has played its last game of this Session. "+
				"Pick next Session's Team on Let's Plan Soccer, and its games join this same calendar: %s", name, nextURL)
		}
		notices = append(notices, calendar.Notice{
			TeamID:      t.ID,
			Day:         day,
			Summary:     name + ": this Session is over",
			Description: description,
			URL:         nextURL,
		})
	}
	return notices
}

func (h *Handler) lookUpDivisions(ctx context.Context, ids []string) divisionFacts {
	until := time.Now().Add(divisionBudget)
	if d, ok := ctx.Deadline(); ok && d.Add(-divisionHeadroom).Before(until) {
		until = d.Add(-divisionHeadroom)
	}
	upstreamCtx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	found := make([]league.DivisionSeason, len(ids))
	errs := make([]error, len(ids))
	var g errgroup.Group
	g.SetLimit(4)
	for i, id := range ids {
		g.Go(func() error {
			// A panic here would not reach the request's recoverer and
			// would take the whole process down.
			defer func() {
				if v := recover(); v != nil {
					errs[i] = fmt.Errorf("%w: division season %s: panic: %v", league.ErrUnavailable, id, v)
				}
			}()
			if ctx.Err() == context.Canceled {
				errs[i] = context.Canceled
				return nil
			}
			found[i], errs[i] = h.Divisions.DivisionSeason(upstreamCtx, id)
			return nil
		})
	}
	_ = g.Wait()
	facts := divisionFacts{found: make(map[string]league.DivisionSeason, len(ids)), failed: map[string]error{}}
	for i, id := range ids {
		switch {
		case errs[i] != nil:
			facts.failed[id] = errs[i]
		case found[i].ID != "" && found[i].ID != id:
			facts.failed[id] = fmt.Errorf("unexpected division ID")
		default:
			facts.found[id] = found[i]
		}
	}
	return facts
}

// laterInLink reports whether the link already holds t in a later Session:
// a Team with the same name, trimmed and ignoring case, and a later season
// number. Another Team of a later Session is someone else's Team, so it
// does not stand in for t's.
func laterInLink(t schedule.Team, teams []schedule.Team) bool {
	season, err := strconv.Atoi(t.Season)
	if err != nil {
		return false
	}
	name := strings.ToUpper(strings.TrimSpace(t.Name))
	return slices.ContainsFunc(teams, func(u schedule.Team) bool {
		s, err := strconv.Atoi(u.Season)
		return err == nil && s > season && strings.ToUpper(strings.TrimSpace(u.Name)) == name
	})
}

// soccerPage is the site's Let's Plan Soccer page, read from LinkBaseURL
// ("https://craigdevjohnson.com/soccer/link/" gives
// "https://craigdevjohnson.com/soccer"), or "" when LinkBaseURL is not that
// shape.
func (h *Handler) soccerPage() string {
	if !strings.HasSuffix(h.LinkBaseURL, "/soccer/link/") {
		return ""
	}
	return strings.TrimSuffix(h.LinkBaseURL, "/link/")
}

func allPast(games []schedule.Game, now time.Time) bool {
	for _, g := range games {
		if g.End.After(now) {
			return false
		}
	}
	return len(games) > 0
}

// sessionOver reports whether a Team's Session is over, and the Mountain
// day its notice goes on. Every game must have ended, by the division's
// game length, and the Team must have played all the division's games or
// gone quietAfter without a game. Ended games alone are not enough: the
// league posts most of a Session's games only after its first one.
//
// The notice goes on the day after the last game, or, when only the quiet
// rule says the Session is over, on the day that rule first holds: the day
// after the last game would by then be a week back, where nobody looks.
// Both come from the games alone, so every fetch writes the same day.
func sessionOver(games []schedule.Game, ds league.DivisionSeason, now time.Time) (time.Time, bool) {
	if len(games) == 0 {
		return time.Time{}, false
	}
	var last, lastEnd time.Time
	for _, g := range games {
		if g.End.After(now) {
			return time.Time{}, false
		}
		if g.End.After(lastEnd) {
			lastEnd = g.End
		}
		if g.Start.After(last) {
			last = g.Start
		}
	}
	played := ds.NumGames > 0 && len(games) >= ds.NumGames
	quietFrom := lastEnd.Add(quietAfter)
	quiet := !now.Before(quietFrom)
	switch {
	case played:
		y, m, d := last.In(league.Mountain).Date()
		return time.Date(y, m, d+1, 0, 0, 0, 0, league.Mountain), true
	case quiet:
		y, m, d := quietFrom.In(league.Mountain).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, league.Mountain), true
	}
	return time.Time{}, false
}
