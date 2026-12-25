package league

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

const (
	// DefaultBaseURL is the league's schedule service, as soccer_scraper used it.
	DefaultBaseURL = "https://lps-api-prod.lps-test.com"
	// DefaultFacilityID is Boise in the league's GET /facilities list.
	DefaultFacilityID = "4"

	maxRetryAfter = 10 * time.Minute
)

// Client reads Teams and the Team list from the league's schedule service.
type Client struct {
	BaseURL    string
	FacilityID string
	HTTP       *http.Client
	Log        *slog.Logger
	Now        func() time.Time // nil uses time.Now

	mu      sync.Mutex
	retryAt time.Time
	last    outcome

	asking sync.Mutex // held while Answering asks the league
}

// NewClient returns a Client for Boise with a 10-second timeout per request.
func NewClient(baseURL string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		FacilityID: DefaultFacilityID,
		HTTP:       &http.Client{Timeout: 10 * time.Second},
	}
}

// teamResponse is the league's answer for GET /teams/{id}, as seen live on
// 2026-10-10: a "team" object, its "games", the division "standings" and a
// "roster". The game ID is "UGameID"; soccer_scraper read "game_id", which
// the league no longer sends, so both are accepted. Numbers and strings are
// both accepted where the league might change its mind, and a missing
// "team" object is told apart from an empty one. FacilityID is where the
// Team plays and UCoachID the league's id for its coach.
type teamResponse struct {
	Team *struct {
		UTeamID      flexString `json:"UTeamID"`
		TeamName     string     `json:"team_name"`
		DivisionName string     `json:"division_name"`
		DivCode      string     `json:"div_code"`
		UDivSeasonID flexString `json:"UDivSeasonID"`
		Season       flexString `json:"Season"`
		FacilityID   flexString `json:"FacilityID"`
		UCoachID     flexString `json:"UCoachID"`
	} `json:"team"`
	Games []struct {
		UGameID           flexString `json:"UGameID"`
		GameID            flexString `json:"game_id"`
		SchedGameDateTime wireString `json:"SchedGameDateTime"`
		FieldName         string     `json:"field_name"`
		Field             flexString `json:"Field"`
		HomeTeam          struct {
			UTeamID  flexString `json:"UTeamID"`
			TeamName wireString `json:"team_name"`
		} `json:"home_team"`
		VisitorTeam struct {
			UTeamID  flexString `json:"UTeamID"`
			TeamName wireString `json:"team_name"`
		} `json:"visitor_team"`
		Result json.RawMessage `json:"result"`
	} `json:"games"`
}

// wireString distinguishes a missing key from an empty string or null.
type wireString struct {
	value   string
	present bool
}

func (s *wireString) UnmarshalJSON(b []byte) error {
	s.present = true
	return json.Unmarshal(b, &s.value)
}

// flexString reads a JSON string, number or null as a string.
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*f = ""
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = flexString(n.String())
	return nil
}

// Team fetches one Team and all of its games, played and remaining.
func (c *Client) Team(ctx context.Context, teamID string) (Team, error) {
	id, err := ValidTeamID(teamID)
	if err != nil {
		return Team{}, err
	}
	team, err := c.readTeam(ctx, id)
	c.note(err)
	return team, err
}

func (c *Client) readTeam(ctx context.Context, id string) (Team, error) {
	resp, err := c.get(ctx, "/teams/"+id)
	if err != nil {
		return Team{}, err
	}
	defer resp.Body.Close()
	switch {
	// Only answers that say the Team is absent mean a wrong Team ID. A 404
	// for a route the league no longer has, a 400, a rate limit, a refusal
	// or a 5xx means the league itself is in trouble and must not read as
	// "this Team is gone", which would empty every Session link.
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusGone:
		if saysMessage(resp.Body, "team not found") {
			return Team{}, ErrTeamNotFound
		}
		return Team{}, fmt.Errorf("%w: team %s: status %d without a team not found message", ErrUnavailable, id, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return Team{}, fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}

	var body teamResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&body); err != nil {
		return Team{}, fmt.Errorf("%w: decoding team %s: %v", ErrUnavailable, id, err)
	}
	if body.Team == nil {
		// Not the shape soccer_scraper knew: a maintenance page or a changed
		// API, not an absent Team.
		return Team{}, fmt.Errorf("%w: team %s: no team object in the answer", ErrUnavailable, id)
	}
	if body.Team.TeamName == "" {
		return Team{}, ErrTeamNotFound
	}
	// A Team at another Facility is not one of ours, though its Team ID is
	// real. A missing FacilityID is not proof of another Facility.
	facility := strings.TrimSpace(string(body.Team.FacilityID))
	if facility != "" && facility != c.FacilityID {
		return Team{}, fmt.Errorf("%w: team %s plays at facility %s, not %s", ErrTeamNotFound, id, facility, c.FacilityID)
	}

	team := Team{
		ID:         id,
		Name:       body.Team.TeamName,
		Division:   Division{ID: string(body.Team.UDivSeasonID), Name: body.Team.DivisionName, Code: body.Team.DivCode},
		Games:      []Game{},
		CoachID:    strings.TrimSpace(string(body.Team.UCoachID)),
		FacilityID: facility,
	}
	if s := string(body.Team.Season); s != "" && s != "0" {
		team.Season = s
	}
	var sawTime, sawHomeName, sawVisitorName bool
	for _, g := range body.Games {
		sawTime = sawTime || g.SchedGameDateTime.present
		sawHomeName = sawHomeName || g.HomeTeam.TeamName.present
		sawVisitorName = sawVisitorName || g.VisitorTeam.TeamName.present

		if g.SchedGameDateTime.value == "" {
			continue
		}
		// Prefer the field's name, falling back to its number. A numbered
		// field ("Field 3") is kept as its number alone; a field the league
		// names any other way is kept as given, so nothing is lost before a
		// person reads it.
		field := strings.TrimSpace(g.FieldName)
		switch n, ok := FieldNumber(field); {
		case ok:
			field = n
		case strings.EqualFold(field, "Field"):
			field = "" // the word alone names nothing
		}
		if field == "" && g.Field != "0" {
			field = strings.TrimSpace(string(g.Field))
		}
		start, err := ParseLeagueTime(g.SchedGameDateTime.value)
		if field == "" || g.HomeTeam.TeamName.value == "" || g.VisitorTeam.TeamName.value == "" {
			if err == nil {
				team.PendingKickoffs = append(team.PendingKickoffs, start)
			}
			continue
		}
		// Dropping an otherwise complete game with an unreadable time
		// would look like a cancellation to subscribed calendars.
		if err != nil {
			return Team{}, fmt.Errorf("%w: team %s game %q: %v", ErrUnavailable, id, string(g.GameID), err)
		}
		gameID := string(g.UGameID)
		if gameID == "" {
			gameID = string(g.GameID)
		}
		team.Games = append(team.Games, Game{
			ID:     gameID,
			Start:  start,
			Field:  field,
			Home:   g.HomeTeam.TeamName.value,
			Away:   g.VisitorTeam.TeamName.value,
			HomeID: strings.TrimSpace(string(g.HomeTeam.UTeamID)),
			AwayID: strings.TrimSpace(string(g.VisitorTeam.UTeamID)),
			Result: gameResult(g.Result),
		})
	}
	if len(body.Games) > 0 && (!sawTime || !sawHomeName || !sawVisitorName) {
		return Team{}, fmt.Errorf("%w: team %s: a required key is missing from every game", ErrUnavailable, id)
	}
	return team, nil
}

func gameResult(raw json.RawMessage) Result {
	var text string
	if len(raw) == 0 || json.Unmarshal(raw, &text) != nil || strings.TrimSpace(text) == "" {
		return Result{}
	}
	if left, right, ok := strings.Cut(text, "-"); ok {
		home, homeOK := parseGoals(left)
		away, awayOK := parseGoals(right)
		if homeOK && awayOK {
			return Result{Score: &Score{Home: home, Away: away}}
		}
	}
	return Result{Text: text}
}

func parseGoals(s string) (int, bool) {
	goals, err := strconv.Atoi(strings.TrimSpace(s))
	return goals, err == nil && !strings.ContainsAny(s, "+-")
}

// saysMessage reports whether a 404 or 410 body is the league's own answer
// for an unknown ID, such as {"message":"team not found"} for a Team ID, as
// seen live on 2026-10-12. An unknown route answers 404 too, with
// {"status":404,"error":"Not Found"}, and other lookups have their own
// messages ("Division Season not found"); none of those says this Team, or
// this division, is gone.
func saysMessage(body io.Reader, message string) bool {
	var b struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 4<<10)).Decode(&b); err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(b.Message), message)
}

func (c *Client) get(ctx context.Context, path string) (*http.Response, error) {
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, ctx.Err()
	}
	c.mu.Lock()
	retryAt := c.retryAt
	c.mu.Unlock()
	if c.now().Before(retryAt) {
		return nil, ErrUnavailable
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		c.rememberRetryAfter(resp, c.now())
	}
	return resp, nil
}

func (c *Client) rememberRetryAfter(resp *http.Response, now time.Time) {
	values := resp.Header.Values("Retry-After")
	if len(values) != 1 {
		return
	}
	delay := retryDelay(strings.Trim(values[0], " \t"), now)
	if delay <= 0 {
		return
	}
	until := now.Add(delay)
	c.mu.Lock()
	extended := until.After(c.retryAt)
	if extended {
		c.retryAt = until
	}
	c.mu.Unlock()
	if extended && c.Log != nil {
		c.Log.Warn("league_retry_after", "status", resp.StatusCode, "retry_at", until.UTC())
	}
}

func retryDelay(value string, now time.Time) time.Duration {
	if date, err := http.ParseTime(value); err == nil {
		// http.ParseTime also accepts fractional seconds and local zones in older dates.
		if strings.Contains(value, ".") || strings.Count(value, ",") > 1 {
			return 0
		}
		if strings.Contains(value, ",") && !strings.HasSuffix(value, " GMT") {
			return 0
		}
		return min(date.Sub(now), maxRetryAfter)
	}
	var delay time.Duration
	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return 0
		}
		delay = min(delay*10+time.Duration(value[i]-'0')*time.Second, maxRetryAfter)
	}
	return delay
}

// listedTeam is one row of the league's Team list, GET
// /teams/search_teams, as seen live on 2026-10-13. The row carries more
// (facility_name, Color, UAltID and fields for a signed-in player), which is
// not read.
type listedTeam struct {
	UTeamID      flexString `json:"UTeamID"`
	TeamName     string     `json:"team_name"`
	DivisionName string     `json:"division_name"`
	DivCode      string     `json:"div_code"`
	UDivSeasonID flexString `json:"UDivSeasonID"`
	Season       flexString `json:"Season"`
	UCoachID     flexString `json:"UCoachID"`
	FacilityID   flexString `json:"FacilityID"`
	Dropped      bool       `json:"Dropped"`
}

// sweepPrefixes are the searches TeamList falls back to when the wildcard
// answers nothing, one per first letter or digit of a Team name.
const sweepPrefixes = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// TeamList lists every Team at the Facility in the current Session and the
// next, from the league's team search. That search's name is a
// case-insensitive prefix match in which "%" is a wildcard, so name=% lists
// them all without a league account. Ended Sessions are not listed. Teams
// that dropped out and Teams at another Facility are left out, and names
// are trimmed.
//
// Only the fixed searches here are ever sent: "%", "_" and "[ ]" are
// wildcards to the league, so text a person typed must never reach it.
func (c *Client) TeamList(ctx context.Context) ([]Listed, error) {
	teams, err := c.readTeamList(ctx)
	c.note(err)
	return teams, err
}

func (c *Client) readTeamList(ctx context.Context) ([]Listed, error) {
	rows, err := c.searchTeams(ctx, "%")
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		// The wildcard stopped working, or the Facility has no Teams. One
		// search per first letter or digit tells the two apart; a name
		// starting with anything else is missed until the wildcard is back.
		if rows, err = c.sweep(ctx); err != nil {
			return nil, err
		}
	}
	teams, _ := c.keep(rows)
	return teams, nil
}

// keep filters and trims the rows of a Team search as TeamList describes. It
// also counts the Facility's rows it left out for want of an ID or a name.
func (c *Client) keep(rows []listedTeam) (teams []Listed, unreadable int) {
	teams = []Listed{}
	for _, r := range rows {
		if r.Dropped {
			continue
		}
		if f := strings.TrimSpace(string(r.FacilityID)); f != "" && f != c.FacilityID {
			continue
		}
		id, name := strings.TrimSpace(string(r.UTeamID)), strings.TrimSpace(r.TeamName)
		if id == "" || name == "" {
			unreadable++
			continue
		}
		season := strings.TrimSpace(string(r.Season))
		if season == "0" {
			season = ""
		}
		teams = append(teams, Listed{
			TeamSummary: TeamSummary{
				ID:   id,
				Name: name,
				Division: Division{
					ID:     strings.TrimSpace(string(r.UDivSeasonID)),
					Name:   strings.TrimSpace(r.DivisionName),
					Code:   strings.TrimSpace(r.DivCode),
					Season: season,
				},
				Season: season,
			},
			CoachID: strings.TrimSpace(string(r.UCoachID)),
		})
	}
	return teams, unreadable
}

// sweep runs one search per sweepPrefixes letter or digit and keeps each
// Team once. Any search failing fails the sweep: a list missing a letter
// would hide those Teams for an hour.
func (c *Client) sweep(ctx context.Context) ([]listedTeam, error) {
	found := make([][]listedTeam, len(sweepPrefixes))
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for i, p := range sweepPrefixes {
		g.Go(func() error {
			rows, err := c.searchTeams(gctx, string(p))
			found[i] = rows
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var rows []listedTeam
	for _, rs := range found {
		for _, r := range rs {
			id := strings.TrimSpace(string(r.UTeamID))
			if seen[id] {
				continue
			}
			seen[id] = true
			rows = append(rows, r)
		}
	}
	return rows, nil
}

// searchTeams makes one Team list search for names starting with prefix.
// An answer this code cannot read is ErrUnavailable; an empty array is not.
func (c *Client) searchTeams(ctx context.Context, prefix string) ([]listedTeam, error) {
	resp, err := c.get(ctx, "/teams/search_teams?name="+url.QueryEscape(prefix)+"&facility_id="+url.QueryEscape(c.FacilityID))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: team list %q: status %d", ErrUnavailable, prefix, resp.StatusCode)
	}
	var rows []listedTeam
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&rows); err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: decoding team list %q: %v", ErrUnavailable, prefix, err)
	}
	return rows, nil
}

// ParseLeagueTime reads a league timestamp as Mountain wall-clock time. The
// league labels Boise's local times as UTC ("...Z" or "+00:00"), so any zone
// suffix is dropped rather than applied.
func ParseLeagueTime(s string) (time.Time, error) {
	s = strings.TrimSuffix(s, "Z")
	if i := strings.LastIndexAny(s, "+-"); i > 10 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '.'); i > 0 {
		s = s[:i]
	}
	t, err := time.Parse("2006-01-02T15:04:05", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("unable to parse league time %q", s)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, Mountain), nil
}
