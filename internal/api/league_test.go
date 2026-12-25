package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/CraigDevJohnson/soccer/internal/league"
)

type fakeStatus struct {
	answering bool
	err       error
}

func (f fakeStatus) Answering(context.Context) (bool, error) { return f.answering, f.err }

// An outage is this route's answer. It is no lost request, so the metric
// that counts those stays still.
func TestLeagueStatus(t *testing.T) {
	for _, tt := range []struct {
		status fakeStatus
		code   int
		body   string
	}{
		{fakeStatus{answering: true}, http.StatusOK, `{"answering":true}`},
		{fakeStatus{}, http.StatusOK, `{"answering":false}`},
		{fakeStatus{err: context.Canceled}, http.StatusServiceUnavailable, `"canceled"`},
	} {
		h, logs := newHandler(fakeTeams{}, fakeDirectory{})
		h.League = tt.status
		w := httptest.NewRecorder()
		h.Router().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/league", nil))
		if w.Code != tt.code || !strings.Contains(w.Body.String(), tt.body) {
			t.Errorf("%+v: %d %s", tt.status, w.Code, w.Body)
		}
		if strings.Contains(logs.String(), "league_unavailable") {
			t.Errorf("%+v logged a lost request: %s", tt.status, logs)
		}
	}
}

type hangs struct{}

func (hangs) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// The site stops waiting after 7 seconds and then blames this backend.
func TestAHungLeagueIsReportedBeforeTheSiteStopsWaiting(t *testing.T) {
	const siteWaits = 7 * time.Second
	for _, path := range []string{"/teams/123456", "/teams?q=rovers", "/divisions", "/teams/123456/next", "/league"} {
		t.Run(path, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := league.NewClient("http://league.test")
				client.HTTP = &http.Client{Transport: hangs{}}
				log := slog.New(slog.NewJSONHandler(io.Discard, nil))
				h, _ := newHandler(client, league.NewSearchDirectory(client, log))
				h.League = client
				start := time.Now()
				w := httptest.NewRecorder()
				h.Router().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
				if took := time.Since(start); took > siteWaits-500*time.Millisecond {
					t.Errorf("answered after %v", took)
				}
				want := "league_unavailable"
				if path == "/league" {
					want = `{"answering":false}`
				}
				if !strings.Contains(w.Body.String(), want) {
					t.Errorf("answered %d %s, want %s", w.Code, w.Body, want)
				}
			})
		})
	}
}
