package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/CraigDevJohnson/soccer/internal/calendar"
	"github.com/CraigDevJohnson/soccer/internal/league"
	"github.com/CraigDevJohnson/soccer/internal/schedule"
)

func TestDivisionLengthAcrossOutputs(t *testing.T) {
	start := at(14, 19)
	h, _ := newHandler(seasonTeams{"111111": weekly("r", start, 1)}, fakeDirectory{})
	h.Next = nil
	h.LinkBaseURL = ""
	var calls atomic.Int32
	h.Divisions = league.NewDivisionCache(divisionFunc(func(_ context.Context, id string) (league.DivisionSeason, error) {
		calls.Add(1)
		return league.DivisionSeason{ID: id, GameLength: 35 * time.Minute}, nil
	}))
	r := h.Router()
	const choice = `{"team_ids":["111111"]}`
	link := decode[struct{ Token string }](t, do(t, r, "POST", "/links", choice))
	if link.Token == "" || calls.Load() != 0 {
		t.Fatal("creating a Session link should only read Teams")
	}

	for _, path := range []string{"/schedule?team=111111", "/teams/111111"} {
		s := decode[schedule.Schedule](t, do(t, r, "GET", path, ""))
		if len(s.Games) != 1 || !s.Games[0].Start.Equal(start) || !s.Games[0].End.Equal(start.Add(35*time.Minute)) {
			t.Errorf("%s: want 19:00 to 19:35, got %+v", path, s.Games)
		}
	}
	events := decode[struct{ Events []calendar.GoogleEvent }](t, do(t, r, "POST", "/events", choice)).Events
	if len(events) != 1 || events[0].Start.DateTime != "2026-10-14T19:00:00-06:00" || events[0].End.DateTime != "2026-10-14T19:35:00-06:00" {
		t.Errorf("Google events: want 19:00 to 19:35, got %+v", events)
	}
	for route, body := range map[string]string{
		"download": do(t, r, "POST", "/calendar", choice).Body.String(),
		"link":     do(t, r, "GET", "/links/"+link.Token, "").Body.String(),
		"link.ics": do(t, r, "GET", "/links/"+link.Token+".ics", "").Body.String(),
		"feed":     decode[feedBody](t, do(t, r, "POST", "/feeds", `{"teams":[["111111"]]}`)).Calendar,
	} {
		for _, want := range []string{
			"UID:game-r1@",
			"DTSTART;TZID=America/Denver:20261014T190000",
			"DTEND;TZID=America/Denver:20261014T193500",
			`DESCRIPTION:Field 1\nROVERS vs OWLS`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", route, want)
			}
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("division reads = %d, want one across all outputs", n)
	}
}

func TestDivisionLengthForSharedGames(t *testing.T) {
	game := league.Game{ID: "g", Start: at(14, 19), Field: "1", HomeID: "111111", AwayID: "222222", Home: "ROVERS", Away: "OWLS"}
	teams := sessionTeams{
		"111111": {Name: "ROVERS", Division: league.Division{ID: "home"}, Games: []league.Game{game}},
		"222222": {Name: "OWLS", Division: league.Division{ID: "away"}, Games: []league.Game{game}},
		"333333": {Name: "IDLE", Division: league.Division{ID: "empty"}},
	}
	h, _ := newHandler(teams, fakeDirectory{})
	h.Divisions = divisionFunc(func(_ context.Context, id string) (league.DivisionSeason, error) {
		length := map[string]time.Duration{"home": 35, "away": 50}[id]
		if length == 0 {
			t.Errorf("unnecessary division read %q", id)
		}
		return league.DivisionSeason{ID: id, GameLength: length * time.Minute, NumGames: 1}, nil
	})
	r := h.Router()
	for ids, minutes := range map[string]time.Duration{
		"222222":                         50,
		"111111&team=222222":             35,
		"222222&team=111111&team=333333": 35,
	} {
		s := decode[schedule.Schedule](t, do(t, r, "GET", "/schedule?team="+ids, ""))
		if len(s.Games) != 1 || s.Games[0].End.Sub(game.Start) != minutes*time.Minute {
			t.Errorf("%s: want one %d minute game, got %+v", ids, minutes, s.Games)
		}
	}

	h.Now = func() time.Time { return game.Start.Add(35 * time.Minute) }
	h.Next = nil
	body := decode[feedBody](t, do(t, r, "POST", "/feeds", `{"teams":[["222222"],["111111"]]}`)).Calendar
	if strings.Count(body, "UID:session-over-") != 2 {
		t.Errorf("want both notices at the shared end, got %s", body)
	}
}

func TestDivisionLengthWithPartialSideIDs(t *testing.T) {
	for _, tc := range []struct {
		name           string
		homeID, awayID string
		homeName       string
	}{
		{"only away ID", "", "111111", "ROVERS FC"},
		{"only away name", "", "", "ROVERS FC"},
		{"one response identifies home despite conflicting names", "222222", "", "OWLS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := league.Game{ID: "shared", Start: at(14, 19), Field: "1", Home: tc.homeName, Away: "OWLS", HomeID: tc.homeID, AwayID: tc.awayID}
			away := home
			away.HomeID, away.AwayID = "", ""
			if tc.homeID != "" {
				away.Away = "OWLS FC"
			}
			h, _ := newHandler(sessionTeams{
				"222222": {Name: "ROVERS", Division: league.Division{ID: "home"}, Games: []league.Game{home}},
				"111111": {Name: "OWLS", Division: league.Division{ID: "away"}, Games: []league.Game{away}},
			}, fakeDirectory{})
			h.Divisions = divisionFunc(func(_ context.Context, id string) (league.DivisionSeason, error) {
				return league.DivisionSeason{ID: id, GameLength: map[string]time.Duration{"home": 35, "away": 50}[id] * time.Minute}, nil
			})
			for _, query := range []string{"222222&team=111111", "111111&team=222222"} {
				s := decode[schedule.Schedule](t, do(t, h.Router(), "GET", "/schedule?team="+query, ""))
				if len(s.Games) != 1 || s.Games[0].End.Sub(home.Start) != 35*time.Minute {
					t.Errorf("expected the home division in both orders, got %+v", s.Games)
				}
			}
		})
	}
}

func TestDivisionLengthSkipsEmptySelections(t *testing.T) {
	h, _ := newHandler(seasonTeams{"111111": weekly("g", at(14, 19), 1)}, fakeDirectory{})
	h.Divisions = divisionFunc(func(context.Context, string) (league.DivisionSeason, error) {
		t.Error("looked up a division with no selected games or possible notice")
		return league.DivisionSeason{}, league.ErrUnavailable
	})
	r := h.Router()
	const excluded = `{"team_ids":["111111"],"excluded":["g1"]}`
	for _, route := range []string{"/calendar", "/events"} {
		if rec := do(t, r, "POST", route, excluded); rec.Code != 200 {
			t.Fatalf("%s: %d", route, rec.Code)
		}
	}
	link := decode[struct{ Token string }](t, do(t, r, "POST", "/links", excluded))
	if rec := do(t, r, "GET", "/links/"+link.Token, ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "BEGIN:VEVENT") {
		t.Fatalf("empty link: %d, expected no games", rec.Code)
	}
}

func TestCanceledDivisionLookupDoesNotReportANoticeFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, logs := newHandler(seasonTeams{"111111": weekly("g", at(4, 19), 8)}, fakeDirectory{})
	h.Divisions = divisionFunc(func(ctx context.Context, id string) (league.DivisionSeason, error) {
		cancel()
		return league.DivisionSeason{}, ctx.Err()
	})
	r := h.Router()
	link := decode[struct{ Token string }](t, do(t, r, "POST", "/links", `{"team_ids":["111111"]}`))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/links/"+link.Token, nil).WithContext(ctx))
	if ctx.Err() == nil || strings.Contains(logs.String(), "session_over_check_failed") {
		t.Fatal("expected caller cancellation without a notice warning")
	}
}

func TestDivisionLengthAndNoticeShareLookup(t *testing.T) {
	for _, tt := range []struct {
		name           string
		minutes        time.Duration
		end            string
		notice, failed bool
	}{
		{"short", 35, "115500", true, false},
		{"long", 50, "121000", false, false},
		{"unspecified", 0, "120500", false, false},
		{"negative", -1, "120500", false, false},
		{"missing", 0, "120500", false, true},
		{"wrong division", 35, "120500", false, true},
		{"panic", 0, "120500", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, logs := newHandler(seasonTeams{"111111": weekly("r", now.Add(-40*time.Minute), 1)}, fakeDirectory{})
			var calls atomic.Int32
			h.Divisions = divisionFunc(func(_ context.Context, id string) (league.DivisionSeason, error) {
				calls.Add(1)
				switch tt.name {
				case "panic":
					panic("broken lookup")
				case "missing":
					return league.DivisionSeason{}, league.ErrDivisionNotFound
				case "wrong division":
					id = "other"
				}
				return league.DivisionSeason{ID: id, GameLength: tt.minutes * time.Minute, NumGames: 1}, nil
			})
			r := h.Router()
			link := decode[struct{ Token string }](t, do(t, r, "POST", "/links", `{"team_ids":["111111"],"included":["r1"]}`))
			for _, elapsed := range []time.Duration{0, 10 * time.Minute} {
				h.Now = func() time.Time { return now.Add(elapsed) }
				calls.Store(0)
				logs.Reset()
				rec := do(t, r, "GET", "/links/"+link.Token, "")
				body := rec.Body.String()
				if rec.Code != http.StatusOK || !strings.Contains(body, "DTEND;TZID=America/Denver:20261010T"+tt.end) || calls.Load() != 1 {
					t.Errorf("after %v: status %d, want end %s and one division read, got %d reads", elapsed, rec.Code, tt.end, calls.Load())
				}
				if got := strings.Contains(body, "UID:session-over-"); got != (tt.notice || elapsed > 0 && !tt.failed) {
					t.Errorf("after %v: notice = %v", elapsed, got)
				}
				if got := strings.Contains(logs.String(), "session_over_check_failed"); got != (tt.failed && elapsed > 0) {
					t.Errorf("after %v: failure log = %v", elapsed, got)
				}
			}
		})
	}
}

func TestDivisionLengthDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		teams := sessionTeams{
			"111111": {Division: league.Division{ID: "slow"}, Games: weekly("r", at(14, 19), 1)},
			"222222": {Division: league.Division{ID: "warm"}, Games: weekly("k", at(14, 20), 1)},
		}
		h, logs := newHandler(teams, fakeDirectory{})
		h.Divisions = league.NewDivisionCache(divisionFunc(func(ctx context.Context, id string) (league.DivisionSeason, error) {
			if id == "warm" {
				return league.DivisionSeason{ID: id, GameLength: 50 * time.Minute}, nil
			}
			<-ctx.Done()
			return league.DivisionSeason{}, ctx.Err()
		}))
		r := h.Router()
		do(t, r, "GET", "/teams/222222", "")
		start := time.Now()
		rec := do(t, r, "POST", "/calendar", `{"team_ids":["111111","222222"]}`)
		if elapsed := time.Since(start); elapsed != 3*time.Second {
			t.Errorf("lookup took %v, want one 3s budget", elapsed)
		}
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, "DTEND;TZID=America/Denver:20261014T194500") ||
			!strings.Contains(body, "DTEND;TZID=America/Denver:20261014T205000") {
			t.Errorf("want fallback and cached ends, got %d %s", rec.Code, body)
		}
		if strings.Contains(logs.String(), "session_over_check_failed") {
			t.Error("download logged a notice failure")
		}

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		req := httptest.NewRequest("GET", "/schedule?team=111111&team=222222", nil).WithContext(ctx)
		rec = httptest.NewRecorder()
		start = time.Now()
		r.ServeHTTP(rec, req)
		s := decode[schedule.Schedule](t, rec)
		if rec.Code != http.StatusOK || time.Since(start) != 0 || len(s.Games) != 2 ||
			s.Games[0].End.Sub(s.Games[0].Start) != 45*time.Minute ||
			s.Games[1].End.Sub(s.Games[1].Start) != 50*time.Minute {
			t.Errorf("inside the deadline margin, want immediate fallback and cached ends, got %d %+v", rec.Code, s.Games)
		}
	})
}
