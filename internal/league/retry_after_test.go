package league

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryAfter(t *testing.T) {
	start := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	date := func(d time.Duration) string { return start.Add(d).Format(http.TimeFormat) }
	huge := strings.Repeat("9", 100)
	for _, tt := range []struct {
		name   string
		status int
		header string
		wait   time.Duration
	}{
		{"seconds", 429, "120", 2 * time.Minute},
		{"date", 503, date(90 * time.Second), 90 * time.Second},
		{"GMT date", 429, date(2 * time.Minute), 2 * time.Minute},
		{"RFC 850 date", 503, "Monday, 14-Dec-26 15:02:00 GMT", 2 * time.Minute},
		{"older HTTP date", 429, start.Add(time.Minute).Format(time.ANSIC), time.Minute},
		{"leading zeros", 503, strings.Repeat("0", 100) + "5", 5 * time.Second},
		{"date cap", 429, date(time.Hour), 10 * time.Minute},
		{"exact cap", 503, "600", 10 * time.Minute},
		{"seconds cap", 503, "601", 10 * time.Minute},
		{"overflow", 429, huge, 10 * time.Minute},
		{"overflow then junk", 503, huge + "s", 0},
		{"missing", 429, "", 0},
		{"zero", 503, "0", 0},
		{"past", 429, date(-time.Second), 0},
		{"now", 503, date(0), 0},
		{"negative", 429, "-1", 0},
		{"positive sign", 429, "+120", 0},
		{"fraction", 503, "1.5", 0},
		{"list", 429, "10, 20", 0},
		{"duplicate headers", 429, "10\n20", 0},
		{"missing on 503", 503, "", 0},
		{"bad date", 429, "tomorrow", 0},
		{"local time zone", 429, "Monday, 14-Dec-26 15:02:00 MST", 0},
		{"fractional timestamp", 503, "Mon, 14 Dec 2026 15:02:00.5 GMT", 0},
		{"zero fraction", 503, "Mon, 14 Dec 2026 15:02:00.0 GMT", 0},
		{"comma fraction", 503, "Mon, 14 Dec 2026 15:02:00,0 GMT", 0},
		{"other status", 502, "120", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					if tt.header != "" {
						w.Header()["Retry-After"] = strings.Split(tt.header, "\n")
					}
					w.WriteHeader(tt.status)
					return
				}
				_, _ = io.WriteString(w, sampleTeam)
			}))
			defer srv.Close()
			c := NewClient(srv.URL)
			now := start
			c.Now = func() time.Time { return now }
			if _, err := c.Team(t.Context(), "123456"); !errors.Is(err, ErrUnavailable) {
				t.Fatalf("initial read: %v", err)
			}
			if tt.wait > 0 {
				now = start.Add(tt.wait - time.Nanosecond)
				if _, err := c.Team(t.Context(), "654321"); !errors.Is(err, ErrUnavailable) || calls.Load() != 1 {
					t.Fatalf("before expiry: %v, calls = %d", err, calls.Load())
				}
			}
			now = start.Add(tt.wait)
			if _, err := c.Team(t.Context(), "654321"); err != nil || calls.Load() != 2 {
				t.Fatalf("next read: %v, calls = %d", err, calls.Load())
			}
		})
	}
}

func TestRetryAfterSharedByAllReadsOnOneClient(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	c.Now = func() time.Time { return time.Unix(1234567890, 0) }
	if _, err := c.TeamList(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := c.DivisionSeason(t.Context(), "123"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Team(ctx, "123456"); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnavailable) || calls.Load() != 1 {
		t.Fatalf("canceled read: %v, calls = %d", err, calls.Load())
	}
	other := NewClient(srv.URL)
	other.Now = c.Now
	if _, err := other.Team(t.Context(), "123456"); !errors.Is(err, ErrUnavailable) || calls.Load() != 2 {
		t.Fatalf("independent client: %v, calls = %d", err, calls.Load())
	}
}

func TestRetryAfterConcurrentResponses(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{}, 3)
	short, long := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/teams/123456", "/teams/234567":
			wait, delay := long, "60"
			if r.URL.Path == "/teams/123456" {
				wait, delay = short, "10"
			}
			started <- struct{}{}
			select {
			case <-wait:
			case <-r.Context().Done():
				return
			}
			w.Header().Set("Retry-After", delay)
		case "/division_seasons/123":
			w.Header().Set("Retry-After", "30")
		default:
			_, _ = io.WriteString(w, sampleTeam)
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	var logs bytes.Buffer
	c.Log = slog.New(slog.NewJSONHandler(&logs, nil))
	start := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC).Add(375 * time.Millisecond)
	var elapsed atomic.Int64
	c.Now = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 3)
	for _, id := range []string{"123456", "234567", "234567"} {
		go func() {
			_, err := c.Team(ctx, id)
			done <- err
		}()
		select {
		case <-started:
		case err := <-done:
			t.Fatalf("request finished before the server released it: %v", err)
		case <-ctx.Done():
			t.Fatal("requests did not reach the league concurrently")
		}
	}
	elapsed.Store(int64(5 * time.Second))
	if _, err := c.DivisionSeason(ctx, "123"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("initial refusal: %v", err)
	}
	close(long)
	for range 2 {
		if err := <-done; !errors.Is(err, ErrUnavailable) {
			t.Errorf("extension: %v", err)
		}
	}
	close(short)
	if err := <-done; !errors.Is(err, ErrUnavailable) {
		t.Errorf("shorter delay: %v", err)
	}
	elapsed.Store(int64(65*time.Second - time.Nanosecond))
	if _, err := c.TeamList(t.Context()); !errors.Is(err, ErrUnavailable) || calls.Load() != 4 {
		t.Errorf("before expiry: %v, calls = %d", err, calls.Load())
	}
	elapsed.Store(int64(65 * time.Second))
	if _, err := c.Team(t.Context(), "456789"); err != nil || calls.Load() != 5 {
		t.Errorf("at expiry: %v, calls = %d", err, calls.Load())
	}
	if strings.Count(logs.String(), `"msg":"league_retry_after"`) != 2 || !strings.Contains(logs.String(), `"retry_at":"2026-12-14T15:01:05.375Z"`) {
		t.Errorf("want the initial deadline and one extension: %s", logs.String())
	}
}
