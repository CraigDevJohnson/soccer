package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/CraigDevJohnson/soccer/internal/league"
)

func TestCalendarPollsHonorRetryAfter(t *testing.T) {
	const choice = `{"team_ids":["111111"]}`
	healthy, _ := newServer(t, fakeTeams{}, fakeDirectory{})
	link := decode[struct{ Token string }](t, do(t, healthy, "POST", "/links", choice))
	if link.Token == "" {
		t.Fatal("expected a Session link")
	}

	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()
	client := league.NewClient(upstream.URL)
	h, logs := newServer(t, client, league.NewSearchDirectory(client, nil))

	for i, req := range []struct{ method, path, body string }{
		{"GET", "/links/" + link.Token + ".ics", ""},
		{"GET", "/links/" + link.Token, ""},
		{"POST", "/calendar", choice},
		{"POST", "/links", choice},
		{"POST", "/events", choice},
		{"POST", "/feeds", `{"teams":[["222222"]]}`},
		{"GET", "/teams?q=private", ""},
	} {
		rec := do(t, h, req.method, req.path, req.body)
		if rec.Code != http.StatusServiceUnavailable || decode[struct{ Code string }](t, rec).Code != "league_unavailable" {
			t.Errorf("request %d: got status %d, want 503 league_unavailable", i+1, rec.Code)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("league received %d requests, want 1", got)
	}
	if strings.Contains(logs.String(), link.Token) || strings.Contains(logs.String(), "private") {
		t.Error("link token or search reached the logs")
	}
}
