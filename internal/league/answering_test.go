package league

import (
	"context"
	"errors"
	"testing"
	"time"
)

// clockAt gives c a clock the test moves.
func clockAt(c *Client) func(time.Duration) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }
	return func(d time.Duration) { now = now.Add(d) }
}

func answering(t *testing.T, c *Client) bool {
	t.Helper()
	ok, err := c.Answering(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestAnsweringAsksOnlyWhenWhatItHeardIsTooOld(t *testing.T) {
	list := leagueAnswer{status: 200, body: "[" + checkRow + "]"}
	for _, tt := range []struct {
		name  string
		team  leagueAnswer
		want  bool
		holds time.Duration
	}{
		{"answers", leagueAnswer{status: 200, body: sampleTeam}, true, 20 * time.Minute},
		{"fails", leagueAnswer{status: 503}, false, time.Minute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, asked := serveCheck(t, list, tt.team)
			move := clockAt(c)
			for _, step := range []struct {
				wait  time.Duration
				reads int
			}{{0, 2}, {tt.holds - time.Second, 2}, {time.Second, 4}} {
				move(step.wait)
				if got := answering(t, c); got != tt.want {
					t.Fatalf("answering = %v, want %v", got, tt.want)
				}
				if got := len(asked()); got != step.reads {
					t.Fatalf("the league was asked %d times, want %d", got, step.reads)
				}
			}
		})
	}
}

// What people look up, and the scheduled check, keep it current for free.
func TestAnsweringReportsWhatOtherReadsHeard(t *testing.T) {
	list := leagueAnswer{status: 200, body: "[" + checkRow + "]"}
	good := leagueAnswer{status: 200, body: sampleTeam}
	down := leagueAnswer{status: 503}
	team := func(ctx context.Context, c *Client) error { _, err := c.Team(ctx, "123456"); return err }
	teamList := func(ctx context.Context, c *Client) error { _, err := c.TeamList(ctx); return err }
	check := func(ctx context.Context, c *Client) error { return c.Check(ctx) }
	for _, tt := range []struct {
		name         string
		search, team leagueAnswer
		read         func(context.Context, *Client) error
		want         bool
	}{
		{"a Team", list, good, team, true},
		{"no such Team", list, leagueAnswer{status: 404, body: `{"message": "team not found"}`}, team, true},
		{"a failed Team", list, down, team, false},
		{"a Team list", list, good, teamList, true},
		{"a failed Team list", down, good, teamList, false},
		{"a check", list, good, check, true},
		{"a check with no Team listed", leagueAnswer{status: 200, body: "[]"}, good, check, true},
		{"a check with no list", down, good, check, false},
		{"a check with an unreadable list", leagueAnswer{status: 200, body: `[{"id": 1, "FacilityID": 4}]`}, good, check, false},
		{"a check with no Team read", list, down, check, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, asked := serveCheck(t, tt.search, tt.team)
			_ = tt.read(t.Context(), c)
			before := len(asked())
			if got := answering(t, c); got != tt.want {
				t.Fatalf("answering = %v, want %v", got, tt.want)
			}
			if got := len(asked()); got != before {
				t.Fatalf("the league was asked %d more times", got-before)
			}
		})
	}
}

func TestAnsweringLearnsNothingFromACanceledRead(t *testing.T) {
	c, _ := serveCheck(t, leagueAnswer{status: 200, body: "[]"}, leagueAnswer{status: 500})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Answering(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	if !answering(t, c) {
		t.Fatal("a canceled read was kept as a failure")
	}
}
