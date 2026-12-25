package lastknown

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/CraigDevJohnson/soccer/internal/league"
)

// sample is the file the archive worker's own test holds it to.
func sample(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/last-known-games.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func from(raw string) *Games {
	return &Games{Read: func(context.Context) ([]byte, error) { return []byte(raw), nil }}
}

var checked = time.Date(2027, 1, 15, 8, 0, 2, 0, time.UTC)

func TestTeam(t *testing.T) {
	team, err := from(sample(t)).Team(t.Context(), "500002", checked.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if team.Name != "TEAM 500002" || team.Season != "176" || team.Division != (league.Division{ID: "100", Name: "Coed B", Code: "CB"}) {
		t.Errorf("team %+v", team.Team)
	}
	if !team.CheckedAt.Equal(checked) || team.GameLength != 35*time.Minute {
		t.Errorf("checked %v, length %v", team.CheckedAt, team.GameLength)
	}
	want := league.Game{ID: "2", Start: time.Date(2027, 1, 20, 19, 0, 0, 0, league.Mountain), Field: "3",
		Home: "TEAM 500001", HomeID: "500001", Away: "TEAM 500002", AwayID: "500002"}
	if len(team.Games) != 2 || team.Games[0] != want {
		t.Errorf("games %+v", team.Games)
	}
}

func TestTeamAge(t *testing.T) {
	// Games far ahead, so that only the age decides.
	later := strings.NewReplacer("2027-01-2", "2027-03-2").Replace(sample(t))
	unknown := strings.Replace(later, `"checked_at": "2027-01-15T08:00:02+00:00",`, "", 1)
	for _, tt := range []struct {
		name, raw string
		now       time.Time
		shown     bool
	}{
		{"just checked", later, checked, true},
		{"seven days", later, checked.Add(MaxAge), true},
		{"over seven days", later, checked.Add(MaxAge + time.Second), false},
		{"checked in the future", later, checked.Add(-time.Second), false},
		{"no known check", unknown, checked, false},
	} {
		_, err := from(tt.raw).Team(t.Context(), "500001", tt.now)
		if shown := err == nil; shown != tt.shown || (!shown && !errors.Is(err, ErrNone)) {
			t.Errorf("%s: %v", tt.name, err)
		}
	}
}

func TestTeamLeavesOutGamesThatHaveStarted(t *testing.T) {
	games := from(sample(t))
	games3 := strings.ReplaceAll(sample(t), "2027-01-27", "2027-01-21")
	between := time.Date(2027, 1, 20, 20, 0, 0, 0, league.Mountain)
	team, err := from(games3).Team(t.Context(), "500001", between)
	if err != nil || len(team.Games) != 1 || team.Games[0].ID != "3" {
		t.Errorf("%+v, %v", team.Games, err)
	}
	// A Team with nothing left is not a Team with no games posted.
	if _, err := from(games3).Team(t.Context(), "500001", between.Add(24*time.Hour)); !errors.Is(err, ErrNone) {
		t.Errorf("all started: %v", err)
	}
	if _, err := games.Team(t.Context(), "999999", checked); !errors.Is(err, ErrNone) {
		t.Errorf("unknown team: %v", err)
	}
}

func TestAnUnreadableFileIsAnErrorAndNotNoGames(t *testing.T) {
	for name, raw := range map[string]string{
		"not JSON":    "<html>",
		"new version": `{"version":2,"divisions":[]}`,
		"bad start":   strings.Replace(sample(t), "2027-01-20T19:00:00", "soon", 1),
	} {
		if _, err := from(raw).Team(t.Context(), "500001", checked); err == nil || errors.Is(err, ErrNone) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFromS3(t *testing.T) {
	t.Setenv("AWS_REGION", "us-west-2")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDEXAMPLE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "example")
	t.Setenv("AWS_SESSION_TOKEN", "session")
	body, status := sample(t), http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/soccer-archive-dev-1/control/last-known-games.json" {
			t.Errorf("asked %s %s", r.Method, r.URL.Path)
		}
		if !strings.Contains(r.Header.Get("Authorization"), "AKIDEXAMPLE/") || r.Header.Get("X-Amz-Security-Token") != "session" {
			t.Errorf("not signed with Lambda's credentials: %v", r.Header)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	t.Setenv("AWS_ENDPOINT_URL_S3", srv.URL)
	games := FromS3("soccer-archive-dev-1")
	if team, err := games.Team(t.Context(), "500001", checked); err != nil || len(team.Games) != 2 {
		t.Errorf("%+v, %v", team, err)
	}
	// S3 answers 403 for a missing file, because the role cannot list.
	status, body = http.StatusForbidden, `<Error><Code>AccessDenied</Code></Error>`
	if _, err := games.Team(t.Context(), "500001", checked); err == nil || errors.Is(err, ErrNone) {
		t.Errorf("refused: %v", err)
	}
	status, body = http.StatusOK, strings.Repeat(" ", maxBytes+1)
	if _, err := games.Team(t.Context(), "500001", checked); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("too large: %v", err)
	}
}
