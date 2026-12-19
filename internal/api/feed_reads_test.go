package api

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CraigDevJohnson/soccer/internal/league"
	"github.com/CraigDevJohnson/soccer/internal/next"
)

// countedTeams counts the reads of each Team. fail, when set, says which
// reads fail, counting from 1. A read that fails still hands back a Team
// with no games, which no caller may use.
type countedTeams struct {
	league.Teams
	fail func(ctx context.Context, id string, read int) error

	mu    sync.Mutex
	reads map[string]int
}

func (c *countedTeams) Team(ctx context.Context, id string) (league.Team, error) {
	c.mu.Lock()
	if c.reads == nil {
		c.reads = map[string]int{}
	}
	c.reads[id]++
	read := c.reads[id]
	c.mu.Unlock()
	if c.fail != nil {
		if err := c.fail(ctx, id, read); err != nil {
			return league.Team{ID: id, Name: "INCOMPLETE"}, err
		}
	}
	return c.Teams.Team(ctx, id)
}

func secondReadFails(_ context.Context, _ string, read int) error {
	if read > 1 {
		return league.ErrUnavailable
	}
	return nil
}

// failedLists is a Team list the league fails to answer for.
type failedLists struct{}

func (failedLists) Listed(context.Context) ([]league.Listed, error) {
	return nil, league.ErrUnavailable
}

const twoTeams = `{"teams":[["111111"],["222222"]]}`

func countedFeed(teams *countedTeams, lists next.Lists) (http.Handler, func() string) {
	h, logs := newHandler(teams, fakeDirectory{})
	h.Next = &next.Resolver{Lists: lists, Divisions: fakeDivisions{}}
	return h.Router(), logs.String
}

// The follow check and the calendar read the same Teams. One answer from
// the league serves both, so a league that fails right after it cannot take
// the calendar down.
func TestFeedReadsEachTeamOnce(t *testing.T) {
	teams := &countedTeams{Teams: fakeTeams{}, fail: secondReadFails}
	h, logs := countedFeed(teams, listOf{})
	rec := do(t, h, "POST", "/feeds", twoTeams)
	if want := map[string]int{"111111": 1, "222222": 1}; !maps.Equal(teams.reads, want) {
		t.Errorf("reads = %v, want %v", teams.reads, want)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got := decode[feedBody](t, rec)
	if want := [][]string{{"111111"}, {"222222"}}; !slices.EqualFunc(got.Teams, want, slices.Equal) {
		t.Errorf("teams = %v, want %v", got.Teams, want)
	}
	if want := []string{"game-g1", "game-g2", "game-g3"}; !slices.Equal(uids(got.Calendar), want) {
		t.Errorf("events = %v, want %v", uids(got.Calendar), want)
	}
	for _, want := range []string{
		"SUMMARY:ROVERS vs BANDITS - Field 1\r\nDTSTART;TZID=America/Denver:20261007T190000\r\nDTEND;TZID=America/Denver:20261007T194500\r\n",
		"SUMMARY:KICKERS vs OWLS - Field 4\r\nDTSTART;TZID=America/Denver:20261014T180000\r\nDTEND;TZID=America/Denver:20261014T184500\r\n",
		"SUMMARY:ROVERS vs KICKERS - Field 2\r\nDTSTART;TZID=America/Denver:20261014T190000\r\nDTEND;TZID=America/Denver:20261014T194500\r\n",
	} {
		if !strings.Contains(got.Calendar, want) {
			t.Errorf("missing %q in:\n%s", want, got.Calendar)
		}
	}
	if strings.Contains(logs(), "follow_check_failed") {
		t.Errorf("logs: %s", logs())
	}
}

// A Team found by the follow check is read once too, next to the Session
// before, which the check already read.
func TestFeedReadsAFollowedTeamOnce(t *testing.T) {
	teams := &countedTeams{fail: secondReadFails, Teams: sessionTeams{
		"111111": {Name: "ROVERS", Season: "173", CoachID: "900001", Games: weekly("r", at(11, 19), 2)},
		"311111": {Name: "ROVERS", Season: "2027", CoachID: "900001", Games: weekly("n", at(25, 19), 1)},
	}}
	h, _ := countedFeed(teams, fakeLists{})
	rec := do(t, h, "POST", "/feeds", `{"teams":[["111111"]]}`)
	if want := map[string]int{"111111": 1, "311111": 1}; !maps.Equal(teams.reads, want) {
		t.Errorf("reads = %v, want %v", teams.reads, want)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got := decode[feedBody](t, rec)
	if want := [][]string{{"311111", "111111"}}; !slices.EqualFunc(got.Teams, want, slices.Equal) {
		t.Errorf("teams = %v, want %v", got.Teams, want)
	}
	if want := []string{"game-r1", "game-r2", "game-n1"}; !slices.Equal(uids(got.Calendar), want) {
		t.Errorf("events = %v, want %v", uids(got.Calendar), want)
	}
}

// Nothing read for one fetch reaches the next: a game the league moved, and
// one it added, are in the next calendar.
func TestFeedReadsTeamsAfreshOnEachFetch(t *testing.T) {
	rovers := league.Team{Name: "ROVERS", Season: "173", Games: []league.Game{
		{ID: "g1", Start: at(14, 19), Field: "1", Home: "ROVERS", Away: "BANDITS"},
	}}
	source := sessionTeams{"111111": rovers}
	teams := &countedTeams{Teams: source}
	h, _ := countedFeed(teams, listOf{})
	first := decode[feedBody](t, do(t, h, "POST", "/feeds", `{"teams":[["111111"]]}`)).Calendar
	if !slices.Equal(uids(first), []string{"game-g1"}) || !strings.Contains(first, ":20261014T190000\r\n") {
		t.Fatalf("first fetch:\n%s", first)
	}

	rovers.Games = []league.Game{
		{ID: "g1", Start: at(14, 21), Field: "3", Home: "ROVERS", Away: "BANDITS"},
		{ID: "g2", Start: at(21, 19), Field: "1", Home: "ROVERS", Away: "OWLS"},
	}
	source["111111"] = rovers
	second := decode[feedBody](t, do(t, h, "POST", "/feeds", `{"teams":[["111111"]]}`)).Calendar
	if !slices.Equal(uids(second), []string{"game-g1", "game-g2"}) || !strings.Contains(second, ":20261014T210000\r\n") ||
		!strings.Contains(second, "SUMMARY:ROVERS vs BANDITS - Field 3\r\n") || strings.Contains(second, ":20261014T190000\r\n") {
		t.Fatalf("second fetch:\n%s", second)
	}
	if teams.reads["111111"] != 2 {
		t.Fatalf("%d reads over two fetches, want 2", teams.reads["111111"])
	}
}

// Only a Team the league answered for in full is used again. After a failed
// follow check the calendar reads the Team itself, and when the league
// fails for that read too, the answer is the usual 503.
func TestFeedReadsAgainAfterAFailedFollowCheck(t *testing.T) {
	defer func(d time.Duration) { followBudget = d }(followBudget)
	followBudget = 50 * time.Millisecond
	firstKickersRead := func(fail func(context.Context) error) func(context.Context, string, int) error {
		return func(ctx context.Context, id string, read int) error {
			if id == "222222" && read == 1 {
				return fail(ctx)
			}
			return nil
		}
	}
	for _, tt := range []struct {
		name   string
		fail   func(ctx context.Context, id string, read int) error
		lists  next.Lists
		reads  map[string]int
		failed int // follow checks
		status int
	}{
		{"unavailable", firstKickersRead(func(context.Context) error { return league.ErrUnavailable }),
			listOf{}, map[string]int{"111111": 1, "222222": 2}, 1, http.StatusOK},
		{"canceled", firstKickersRead(func(context.Context) error { return context.Canceled }),
			listOf{}, map[string]int{"111111": 1, "222222": 2}, 1, http.StatusOK},
		{"runs out of time", firstKickersRead(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }),
			listOf{}, map[string]int{"111111": 1, "222222": 2}, 1, http.StatusOK},
		{"Team list fails after the Teams are read", secondReadFails,
			failedLists{}, map[string]int{"111111": 1, "222222": 1}, 2, http.StatusOK},
		{"league fails for one Team throughout", func(_ context.Context, id string, _ int) error {
			if id == "222222" {
				return league.ErrUnavailable
			}
			return nil
		}, listOf{}, map[string]int{"111111": 1, "222222": 2}, 1, http.StatusServiceUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			teams := &countedTeams{Teams: fakeTeams{}, fail: tt.fail}
			h, logs := countedFeed(teams, tt.lists)
			rec := do(t, h, "POST", "/feeds", twoTeams)
			if !maps.Equal(teams.reads, tt.reads) {
				t.Errorf("reads = %v, want %v", teams.reads, tt.reads)
			}
			if n := strings.Count(logs(), `"msg":"follow_check_failed"`); n != tt.failed {
				t.Errorf("%d follow_check_failed lines, want %d: %s", n, tt.failed, logs())
			}
			if rec.Code != tt.status {
				t.Fatalf("%d %s, want %d", rec.Code, rec.Body, tt.status)
			}
			if tt.status != http.StatusOK {
				const want = `{"code":"league_unavailable","message":"the league's schedule service is not answering"}`
				if got := strings.TrimSpace(rec.Body.String()); got != want {
					t.Errorf("body = %s, want %s", got, want)
				}
				return
			}
			got := decode[feedBody](t, rec)
			if want := [][]string{{"111111"}, {"222222"}}; !slices.EqualFunc(got.Teams, want, slices.Equal) {
				t.Errorf("teams = %v, want %v", got.Teams, want)
			}
			if want := []string{"game-g1", "game-g2", "game-g3"}; !slices.Equal(uids(got.Calendar), want) {
				t.Errorf("events = %v, want %v", uids(got.Calendar), want)
			}
		})
	}
}
