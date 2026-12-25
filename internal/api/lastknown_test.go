package api

import (
	"context"
	"encoding/json"
	"errors"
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

func TestAHungLeagueLeavesTimeToReadLastKnownGames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := league.NewClient("http://league.test")
		client.HTTP = &http.Client{Transport: hangs{}}
		h, _ := newHandler(client, fakeDirectory{})
		h.LastKnown = &fakeLastKnown{}
		start := time.Now()
		w := ask(h, http.MethodGet, "/teams/111111?last_known=true", "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "last_known") {
			t.Errorf("answered %d %s", w.Code, w.Body)
		}
		if took := time.Since(start); took != leagueShare {
			t.Errorf("answered after %v", took)
		}
	})
}
