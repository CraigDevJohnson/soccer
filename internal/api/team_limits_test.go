package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"testing"

	"github.com/CraigDevJohnson/soccer/internal/calendar"
	"github.com/CraigDevJohnson/soccer/internal/league"
)

// anyTeams knows every Team ID. Each Team has one remaining game, whose ID
// is the Team ID.
type anyTeams struct{}

func (anyTeams) Team(_ context.Context, id string) (league.Team, error) {
	return league.Team{ID: id, Name: "TEAM " + id, Season: "173", Games: []league.Game{
		{ID: id, Start: at(14, 19), Field: "1", Home: "TEAM " + id, Away: "OWLS"},
	}}, nil
}

func teamIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = strconv.Itoa(700001 + i)
	}
	return ids
}

func jsonBody(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A Member's calendar holds ten Remembered teams with two Team IDs each, and
// every game of all twenty.
func TestFeedHoldsTenRememberedTeams(t *testing.T) {
	h, logs := newServer(t, anyTeams{}, fakeDirectory{})
	ids := teamIDs(20)
	remembered := slices.Collect(slices.Chunk(ids, 2))
	rec := do(t, h, "POST", "/feeds", jsonBody(t, map[string]any{"teams": remembered}))
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got := decode[feedBody](t, rec)
	if !slices.EqualFunc(got.Teams, remembered, slices.Equal) {
		t.Errorf("teams = %v, want %v", got.Teams, remembered)
	}
	want := make([]string, len(ids))
	for i, id := range ids {
		want[i] = "game-" + id
	}
	if events := slices.Sorted(slices.Values(uids(got.Calendar))); !slices.Equal(events, want) {
		t.Errorf("events = %v, want %v\nlogs: %s", events, want, logs)
	}
}

// The site's daily update asks for every Team ID of a Member at once, so a
// download and Google events take as many as a Member link holds.
func TestDownloadAndEventsTakeAMembersTeams(t *testing.T) {
	h, _ := newServer(t, anyTeams{}, fakeDirectory{})
	ids := teamIDs(20)
	body := jsonBody(t, map[string]any{"team_ids": ids})

	rec := do(t, h, "POST", "/calendar", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("calendar: %d %s", rec.Code, rec.Body)
	}
	if n := len(uids(rec.Body.String())); n != len(ids) {
		t.Errorf("calendar has %d events, want %d", n, len(ids))
	}
	rec = do(t, h, "POST", "/events", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("events: %d %s", rec.Code, rec.Body)
	}
	if n := len(decode[struct{ Events []calendar.GoogleEvent }](t, rec).Events); n != len(ids) {
		t.Errorf("%d Google events, want %d", n, len(ids))
	}
}

// A schedule and a Session link stay at the ten Teams a person picks.
func TestScheduleAndSessionLinkTakeTenTeams(t *testing.T) {
	h, _ := newServer(t, anyTeams{}, fakeDirectory{})
	rec := do(t, h, "GET", "/schedule?"+url.Values{"team": teamIDs(10)}.Encode(), "")
	if rec.Code != http.StatusOK || len(decode[scheduleBody](t, rec).Teams) != 10 {
		t.Errorf("schedule: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, "POST", "/links", jsonBody(t, map[string]any{"team_ids": teamIDs(10)}))
	if rec.Code != http.StatusCreated {
		t.Fatalf("new link: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, "GET", "/links/"+decode[struct{ Token string }](t, rec).Token, "")
	if rec.Code != http.StatusOK || len(uids(rec.Body.String())) != 10 {
		t.Errorf("link: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, "GET", "/links/"+token(t, 10), ""); rec.Code != http.StatusOK {
		t.Errorf("link written by hand: %d %s", rec.Code, rec.Body)
	}
}

// One Team over a route's limit is refused before the league is asked.
func TestOneTeamTooMany(t *testing.T) {
	tooMany := func(what string) string {
		return `{"code":"invalid_team_id","details":["at most ` + what + `"],"message":"check the team IDs"}` + "\n"
	}
	eleven, twentyOne := teamIDs(11), teamIDs(21)
	for name, tc := range map[string]struct {
		method, target, body string
		status               int
		want                 string
	}{
		"schedule": {"GET", "/schedule?" + url.Values{"team": eleven}.Encode(), "",
			http.StatusBadRequest, tooMany("10 teams can be combined")},
		"new Session link": {"POST", "/links", jsonBody(t, map[string]any{"team_ids": eleven}),
			http.StatusBadRequest, tooMany("10 teams can be combined")},
		"Session link": {"GET", "/links/" + token(t, 11), "",
			http.StatusNotFound, `{"code":"invalid_link","message":"this calendar link is not valid"}` + "\n"},
		"download": {"POST", "/calendar", jsonBody(t, map[string]any{"team_ids": twentyOne}),
			http.StatusBadRequest, tooMany("20 teams can be combined")},
		"Google events": {"POST", "/events", jsonBody(t, map[string]any{"team_ids": twentyOne}),
			http.StatusBadRequest, tooMany("20 teams can be combined")},
		"Member link": {"POST", "/feeds", jsonBody(t, map[string]any{"teams": slices.Collect(slices.Chunk(eleven, 1))}),
			http.StatusBadRequest, tooMany("10 Remembered teams")},
	} {
		t.Run(name, func(t *testing.T) {
			teams := &countedTeams{Teams: anyTeams{}}
			h, _ := newServer(t, teams, fakeDirectory{})
			rec := do(t, h, tc.method, tc.target, tc.body)
			if rec.Code != tc.status || rec.Body.String() != tc.want {
				t.Errorf("%d %s, want %d %s", rec.Code, rec.Body, tc.status, tc.want)
			}
			if len(teams.reads) != 0 {
				t.Errorf("read %v", teams.reads)
			}
		})
	}
}

// token is a Session link token for n Teams, written by hand because the
// backend refuses to make one for more than ten.
func token(t *testing.T, n int) string {
	t.Helper()
	return base64.RawURLEncoding.EncodeToString([]byte(jsonBody(t, map[string]any{"v": 1, "t": teamIDs(n), "s": now.Unix()})))
}
