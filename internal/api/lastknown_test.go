package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/CraigDevJohnson/soccer/internal/lastknown"
	"github.com/CraigDevJohnson/soccer/internal/league"
	"github.com/CraigDevJohnson/soccer/internal/link"
	"github.com/CraigDevJohnson/soccer/internal/schedule"
)

type fakeLastKnown struct {
	err   error
	asked int
}

func (f *fakeLastKnown) Team(ctx context.Context, id string, _ time.Time) (lastknown.Team, error) {
	f.asked++
	if err := ctx.Err(); err != nil {
		return lastknown.Team{}, err
	}
	if f.err != nil {
		return lastknown.Team{}, f.err
	}
	return lastknown.Team{
		Team: league.Team{ID: id, Name: "ROVERS", Season: "173", Games: []league.Game{
			{ID: "g3", Start: at(14, 19), Field: "2", Home: "ROVERS", Away: "KICKERS", HomeID: id},
		}},
		CheckedAt: at(9, 4), GameLength: 35 * time.Minute,
	}, nil
}

func ask(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.Router().ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestLastKnownGamesWhileTheLeagueIsDown(t *testing.T) {
	h, logs := newHandler(fakeTeams{down: true}, fakeDirectory{})
	h.LastKnown = &fakeLastKnown{}
	w := ask(h, http.MethodGet, "/teams/111111?last_known=true", "")
	var got struct {
		Teams     []struct{ ID, Name string }
		Games     []schedule.Game
		LastKnown struct {
			CheckedAt time.Time `json:"checked_at"`
		} `json:"last_known"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	if !got.LastKnown.CheckedAt.Equal(at(9, 4)) {
		t.Errorf("checked at %v", got.LastKnown.CheckedAt)
	}
	if len(got.Teams) != 1 || len(got.Games) != 1 || !got.Games[0].Remaining || !got.Games[0].End.Equal(at(14, 19).Add(35*time.Minute)) {
		t.Errorf("answered %s", w.Body)
	}
	// The league failed this request whatever the page can show instead.
	if n := strings.Count(logs.String(), `"league_unavailable"`); n != 1 {
		t.Errorf("%d league_unavailable lines: %s", n, logs)
	}
}

func TestLastKnownGamesAreNotOffered(t *testing.T) {
	for _, tt := range []struct {
		name  string
		teams fakeTeams
		known fakeLastKnown
		path  string
		code  int
		asked int
		body  string
		log   string
	}{
		{"the league answers", fakeTeams{}, fakeLastKnown{}, "/teams/111111?last_known=true", http.StatusOK, 0, `"games"`, ""},
		{"the league has no such Team", fakeTeams{}, fakeLastKnown{}, "/teams/999999?last_known=true", http.StatusNotFound, 0, "team_not_found", ""},
		{"not a Team ID", fakeTeams{down: true}, fakeLastKnown{}, "/teams/abc?last_known=true", http.StatusBadRequest, 0, "invalid_team_id", ""},
		{"nobody asked for them", fakeTeams{down: true}, fakeLastKnown{}, "/teams/111111", http.StatusServiceUnavailable, 0, "league_unavailable", ""},
		{"none young enough", fakeTeams{down: true}, fakeLastKnown{err: lastknown.ErrNone}, "/teams/111111?last_known=true", http.StatusServiceUnavailable, 1, "league_unavailable", ""},
		{"the file cannot be read", fakeTeams{down: true}, fakeLastKnown{err: errors.New("denied")}, "/teams/111111?last_known=true", http.StatusServiceUnavailable, 1, "league_unavailable", "last_known_unavailable"},
	} {
		h, logs := newHandler(tt.teams, fakeDirectory{})
		h.LastKnown = &tt.known
		w := ask(h, http.MethodGet, tt.path, "")
		if w.Code != tt.code || !strings.Contains(w.Body.String(), tt.body) || strings.Contains(w.Body.String(), "last_known") {
			t.Errorf("%s: %d %s", tt.name, w.Code, w.Body)
		}
		if tt.known.asked != tt.asked {
			t.Errorf("%s: read the archive %d times", tt.name, tt.known.asked)
		}
		if strings.Contains(logs.String(), "last_known_unavailable") != (tt.log != "") {
			t.Errorf("%s: logged %s", tt.name, logs)
		}
	}
}

// A calendar app would delete the games an old copy is missing.
func TestNoOtherRouteUsesLastKnownGames(t *testing.T) {
	token, err := link.Encode(schedule.Selection{TeamIDs: []string{"111111"}, Since: now})
	if err != nil {
		t.Fatal(err)
	}
	choice := `{"team_ids":["111111"]}`
	for _, tt := range []struct{ method, path, body string }{
		{http.MethodGet, "/schedule?team=111111&last_known=true", ""},
		{http.MethodGet, "/teams/111111/next?last_known=true", ""},
		{http.MethodPost, "/calendar?last_known=true", choice},
		{http.MethodPost, "/links?last_known=true", choice},
		{http.MethodGet, "/links/" + token + ".ics?last_known=true", ""},
		{http.MethodPost, "/feeds?last_known=true", `{"teams":[["111111"]]}`},
		{http.MethodPost, "/events?last_known=true", choice},
	} {
		h, _ := newHandler(fakeTeams{down: true}, fakeDirectory{})
		known := &fakeLastKnown{}
		h.LastKnown = known
		w := ask(h, tt.method, tt.path, tt.body)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "league_unavailable") {
			t.Errorf("%s %s: %d %s", tt.method, tt.path, w.Code, w.Body)
		}
		if known.asked != 0 {
			t.Errorf("%s %s read the archive", tt.method, tt.path)
		}
	}
}

// answersAfter is a league that answers for any Team, slowly.
type answersAfter time.Duration

func (d answersAfter) RoundTrip(r *http.Request) (*http.Response, error) {
	select {
	case <-time.After(time.Duration(d)):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	body := `{"team":{"UTeamID":111111,"team_name":"ROVERS","FacilityID":4},"games":[]}`
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// The page always asks for last known games, so asking must not cost it a
// slow league's live ones.
func TestLastKnownGamesNeverCutTheLeagueShort(t *testing.T) {
	for _, tt := range []struct {
		name   string
		league http.RoundTripper
		live   bool
		took   time.Duration
	}{
		{"answers at once", answersAfter(0), true, 0},
		{"answers late", answersAfter(requestDeadline - time.Millisecond), true, requestDeadline - time.Millisecond},
		{"hangs", hangs{}, false, requestDeadline},
	} {
		synctest.Test(t, func(t *testing.T) {
			client := league.NewClient("http://league.test")
			client.HTTP = &http.Client{Transport: tt.league}
			h, _ := newHandler(client, fakeDirectory{})
			h.LastKnown = &fakeLastKnown{}
			start := time.Now()
			w := ask(h, http.MethodGet, "/teams/111111?last_known=true", "")
			if live := !strings.Contains(w.Body.String(), "last_known"); w.Code != http.StatusOK || live != tt.live {
				t.Errorf("%s: answered %d %s", tt.name, w.Code, w.Body)
			}
			if took := time.Since(start); took != tt.took {
				t.Errorf("%s: answered after %v", tt.name, took)
			}
		})
	}
}

type panics struct{}

func (panics) Team(context.Context, string, time.Time) (lastknown.Team, error) { panic("unreadable") }

// The early read has a goroutine of its own, where a panic would take the
// whole process down.
func TestAPanicReadingLastKnownGamesFailsOnlyItsRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := league.NewClient("http://league.test")
		client.HTTP = &http.Client{Transport: hangs{}}
		h, _ := newHandler(client, fakeDirectory{})
		h.LastKnown = panics{}
		if w := ask(h, http.MethodGet, "/teams/111111?last_known=true", ""); w.Code != http.StatusInternalServerError {
			t.Errorf("answered %d %s", w.Code, w.Body)
		}
	})
}

// The clock moves on while the file is read.
func TestReadingLastKnownGamesUsesOneClock(t *testing.T) {
	clock := now
	file := fmt.Sprintf(`{"version":1,"divisions":[{"id":"1","checked_at":%q,"teams":[{"id":"111111","name":"ROVERS"}],
		"games":[{"id":"g3","start":%q,"field":"2","home_id":"111111","home":"ROVERS","away_id":"2","away":"KICKERS"}]}]}`,
		now.Add(-lastknown.MaxAge).Format(time.RFC3339), now.Format("2006-01-02T15:04:05"))
	h, _ := newHandler(fakeTeams{down: true}, fakeDirectory{})
	h.Now = func() time.Time { return clock }
	h.LastKnown = &lastknown.Games{Read: func(context.Context) ([]byte, error) {
		clock = clock.Add(time.Second)
		return []byte(file), nil
	}}
	w := ask(h, http.MethodGet, "/teams/111111?last_known=true", "")
	var got schedule.Schedule
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	// The game and the check are at their limits at the time of asking. A
	// later as_of would call the game started and the check too old.
	if !got.AsOf.Equal(now) || len(got.Games) != 1 || !got.Games[0].Remaining {
		t.Errorf("answered %s", w.Body)
	}
}
