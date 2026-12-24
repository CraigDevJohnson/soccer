package league

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const (
	checkSearch = "/teams/search_teams?name=B&facility_id=4"
	checkTeam   = "/teams/123456"
	checkRow    = `{"UTeamID": 123456, "team_name": "BANDITS", "Dropped": false, "FacilityID": 4}`
)

type leagueAnswer struct {
	status int
	body   string
	header http.Header
}

// serveCheck is a league that answers a search with one answer and any Team
// with the other. It returns what it was asked, in order.
func serveCheck(t *testing.T, search, team leagueAnswer) (*Client, func() []string) {
	t.Helper()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		answer := team
		if r.URL.Path == "/teams/search_teams" {
			answer = search
		}
		for name, values := range answer.header {
			w.Header()[name] = values
		}
		w.WriteHeader(answer.status)
		_, _ = io.WriteString(w, answer.body)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL), func() []string { return asked }
}

func TestCheckReadsTheListAndItsFirstTeam(t *testing.T) {
	list := `[
	  {"UTeamID": 111111, "team_name": "BEARS", "Dropped": true, "FacilityID": 4},
	  {"UTeamID": 222222, "team_name": "BOLTS", "Dropped": false, "FacilityID": 7},
	  {"UTeamID": null, "team_name": "BLANK", "Dropped": false, "FacilityID": 4},
	  ` + checkRow + `,
	  {"UTeamID": 333333, "team_name": "BLUES", "Dropped": false, "FacilityID": 4}]`
	c, asked := serveCheck(t, leagueAnswer{status: 200, body: list}, leagueAnswer{status: 200, body: sampleTeam})
	if err := c.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if want := []string{checkSearch, checkTeam}; !slices.Equal(asked(), want) {
		t.Fatalf("the league was asked %q, want %q", asked(), want)
	}
}

func TestCheckPassesOnAListWithNoTeams(t *testing.T) {
	for name, list := range map[string]string{
		"empty":         `[]`,
		"only dropped":  `[{"UTeamID": 111111, "team_name": "BEARS", "Dropped": true, "FacilityID": 4}]`,
		"only far away": `[{"UTeamID": 222222, "team_name": "BOLTS", "Dropped": false, "FacilityID": 7}]`,
	} {
		t.Run(name, func(t *testing.T) {
			c, asked := serveCheck(t, leagueAnswer{status: 200, body: list}, leagueAnswer{status: 500})
			if err := c.Check(t.Context()); err != nil {
				t.Fatal(err)
			}
			if want := []string{checkSearch}; !slices.Equal(asked(), want) {
				t.Fatalf("the league was asked %q, want %q", asked(), want)
			}
		})
	}
}

func TestCheckFailsWhenTheLeagueDoes(t *testing.T) {
	list := leagueAnswer{status: 200, body: "[" + checkRow + "]"}
	for _, tt := range []struct {
		name         string
		search, team leagueAnswer
		asked        []string
		want         error
	}{
		{"search refused", leagueAnswer{status: 500}, leagueAnswer{status: 200, body: sampleTeam}, []string{checkSearch}, ErrUnavailable},
		{"search is not a list", leagueAnswer{status: 200, body: `{"teams": []}`}, leagueAnswer{status: 200, body: sampleTeam}, []string{checkSearch}, ErrUnavailable},
		{"rows lost their ID", leagueAnswer{status: 200, body: `[{"id": 123456, "team_name": "BANDITS", "FacilityID": 4}]`}, leagueAnswer{status: 200, body: sampleTeam}, []string{checkSearch}, ErrUnavailable},
		{"rows lost their name", leagueAnswer{status: 200, body: `[{"UTeamID": 123456, "name": "BANDITS", "FacilityID": 4}]`}, leagueAnswer{status: 200, body: sampleTeam}, []string{checkSearch}, ErrUnavailable},
		{"Team refused", list, leagueAnswer{status: 502}, []string{checkSearch, checkTeam}, ErrUnavailable},
		{"Team is unreadable", list, leagueAnswer{status: 200, body: `{"data": {}}`}, []string{checkSearch, checkTeam}, ErrUnavailable},
		{"listed Team is not found", list, leagueAnswer{status: 404, body: `{"message": "team not found"}`}, []string{checkSearch, checkTeam}, ErrTeamNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, asked := serveCheck(t, tt.search, tt.team)
			if err := c.Check(t.Context()); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if !slices.Equal(asked(), tt.asked) {
				t.Fatalf("the league was asked %q, want %q", asked(), tt.asked)
			}
		})
	}
}

// runCheck runs one check and returns its result and its log lines.
func runCheck(t *testing.T, ctx context.Context, c *Client) (bool, []map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	c.Log = log
	passed := RunCheck(ctx, c, log)
	var lines []map[string]any
	for dec := json.NewDecoder(&buf); dec.More(); {
		var line map[string]any
		if err := dec.Decode(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	return passed, lines
}

// The alarm and its runbook read these fields.
func TestRunCheckWritesOneLine(t *testing.T) {
	list := leagueAnswer{status: 200, body: "[" + checkRow + "]"}

	c, _ := serveCheck(t, list, leagueAnswer{status: 200, body: sampleTeam})
	passed, lines := runCheck(t, t.Context(), c)
	if !passed || len(lines) != 1 {
		t.Fatalf("passed = %v with %d lines, want true with one: %v", passed, len(lines), lines)
	}
	line := lines[0]
	if _, isNumber := line["ms"].(float64); line["msg"] != "league_check" || line["level"] != "INFO" || line["result"] != "ok" || !isNumber {
		t.Errorf("a passed check logged %v", line)
	}
	if _, has := line["err"]; has {
		t.Errorf("a passed check logged an err: %v", line)
	}

	c, _ = serveCheck(t, list, leagueAnswer{status: 502})
	passed, lines = runCheck(t, t.Context(), c)
	if passed || len(lines) != 1 {
		t.Fatalf("passed = %v with %d lines, want false with one: %v", passed, len(lines), lines)
	}
	line = lines[0]
	reason, _ := line["err"].(string)
	if _, isNumber := line["ms"].(float64); line["msg"] != "league_check" || line["level"] != "WARN" || line["result"] != "failed" || !isNumber || !strings.Contains(reason, "502") {
		t.Errorf("a failed check logged %v", line)
	}
}

// A pause the league asked for in answer to a request holds the check too.
func TestRunCheckHonorsRetryAfter(t *testing.T) {
	throttled := true
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch {
		case throttled:
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(http.StatusTooManyRequests)
		case r.URL.Path == "/teams/search_teams":
			_, _ = io.WriteString(w, "["+checkRow+"]")
		default:
			_, _ = io.WriteString(w, sampleTeam)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }
	if _, err := c.Team(t.Context(), "654321"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	throttled = false

	now = now.Add(2*time.Minute - time.Nanosecond)
	if passed, lines := runCheck(t, t.Context(), c); passed || len(lines) != 1 || lines[0]["result"] != "failed" || calls != 1 {
		t.Fatalf("during the pause: passed = %v, %d league requests, logged %v", passed, calls, lines)
	}
	now = now.Add(time.Nanosecond)
	if passed, lines := runCheck(t, t.Context(), c); !passed || len(lines) != 1 || lines[0]["result"] != "ok" || calls != 3 {
		t.Fatalf("after the pause: passed = %v, %d league requests, logged %v", passed, calls, lines)
	}
}

type silentLeague struct{}

func (silentLeague) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// Lambda stops the function at 10 seconds, so a check that outlasts that
// would write no line and count as a crash.
func TestRunCheckEndsBeforeLambdaStopsIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewClient("https://league.invalid")
		c.HTTP.Transport = silentLeague{}
		passed, lines := runCheck(t, t.Context(), c)
		if passed || len(lines) != 1 || lines[0]["result"] != "failed" || lines[0]["ms"] != 8000.0 {
			t.Fatalf("a silent league: passed = %v, logged %v", passed, lines)
		}
	})
}
