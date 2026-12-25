package lastknown

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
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

// twoDivisions is a file whose two divisions were checked this long before
// checked. ROVERS is in the first and also plays in the second.
func twoDivisions(home, other time.Duration) string {
	return fmt.Sprintf(`{"version":1,"divisions":[
			{"id":"100","name":"Coed B","code":"CB","season":176,"game_minutes":35,"checked_at":%q,
			 "teams":[{"id":"1","name":"ROVERS"},{"id":"2","name":"OWLS"}],
			 "games":[{"id":"10","start":"2027-01-20T19:00:00","field":"1","home_id":"1","home":"ROVERS","away_id":"2","away":"OWLS"},
			          {"id":"30","start":"2027-01-22T19:00:00","field":"1","home_id":"1","home":"ROVERS","away_id":"3","away":"HAWKS"}]},
			{"id":"101","name":"Coed C","code":"CC","season":176,"game_minutes":45,"checked_at":%q,
			 "teams":[{"id":"3","name":"HAWKS"}],
			 "games":[{"id":"21","start":"2027-01-21T19:00:00","field":"2","home_id":"3","home":"HAWKS","away_id":"1","away":"ROVERS"},
			          {"id":"30","start":"2027-01-22T20:00:00","field":"2","home_id":"1","home":"ROVERS","away_id":"3","away":"HAWKS"},
			          {"id":"22","start":"2027-01-23T19:00:00","field":"2","home_id":"4","home":"FINCHES","away_id":"3","away":"HAWKS"}]}]}`,
		checked.Add(-home).Format(time.RFC3339), checked.Add(-other).Format(time.RFC3339))
}

// The league can list a Team's game in another division, or name no division
// for a Team at all.
func TestTeamFindsItsGamesInEveryDivision(t *testing.T) {
	const day = 24 * time.Hour
	coedB := league.Division{ID: "100", Name: "Coed B", Code: "CB"}
	for _, tt := range []struct {
		name        string
		home, other time.Duration
		id          string
		games       string
		age         time.Duration
		division    league.Division
		length      time.Duration
		start30     int
	}{
		{"the older check dates them all", day, 2 * day, "1", "10 21 30", 2 * day, coedB, 35 * time.Minute, 19},
		{"the newer copy of a game wins", 2 * day, day, "1", "10 21 30", 2 * day, coedB, 35 * time.Minute, 20},
		{"a division too old gives none", day, 8 * day, "1", "10 30", day, coedB, 35 * time.Minute, 19},
		{"its own older check still dates it", 2 * day, day, "2", "10", 2 * day, coedB, 35 * time.Minute, 0},
		{"no division lists it", day, day, "4", "22", day, league.Division{}, 45 * time.Minute, 0},
	} {
		team, err := from(twoDivisions(tt.home, tt.other)).Team(t.Context(), tt.id, checked)
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		var ids []string
		for _, g := range team.Games {
			ids = append(ids, g.ID)
			if g.ID == "30" && g.Start.Hour() != tt.start30 {
				t.Errorf("%s: game 30 starts %v", tt.name, g.Start)
			}
		}
		slices.Sort(ids)
		if strings.Join(ids, " ") != tt.games || !team.CheckedAt.Equal(checked.Add(-tt.age)) {
			t.Errorf("%s: games %v checked %v", tt.name, ids, team.CheckedAt)
		}
		if team.Name == "" || team.Season != "176" || team.Division != tt.division || team.GameLength != tt.length {
			t.Errorf("%s: %+v", tt.name, team)
		}
	}
}

// Another division that lists the Team's games never stretches the limit.
func TestATeamsOwnDivisionDecidesItsSevenDays(t *testing.T) {
	raw := twoDivisions(MaxAge, 24*time.Hour)
	if team, err := from(raw).Team(t.Context(), "1", checked); err != nil || team.CheckedAt != checked.Add(-MaxAge) {
		t.Errorf("at seven days: %v, %v", team.CheckedAt, err)
	}
	if team, err := from(raw).Team(t.Context(), "1", checked.Add(time.Second)); !errors.Is(err, ErrNone) {
		t.Errorf("a second later: %+v, %v", team, err)
	}
}

// The worker names the Team under its own division even when only another
// division lists its games, and gives no time for one it never checked.
func TestAnOwnDivisionThatListsNoGamesStillDecides(t *testing.T) {
	for _, tt := range []struct {
		name, own string
		shown     bool
	}{
		{"checked eight days ago", `"` + checked.Add(-8*24*time.Hour).Format(time.RFC3339) + `"`, false},
		{"never checked", "null", false},
		{"checked five days ago", `"` + checked.Add(-5*24*time.Hour).Format(time.RFC3339) + `"`, true},
	} {
		raw := strings.Replace(twoDivisions(0, 24*time.Hour), `{"version":1,"divisions":[`, `{"version":1,"divisions":[
			{"id":"102","name":"Coed D","code":"CD","season":176,"game_minutes":40,"checked_at":`+tt.own+`,"teams":[{"id":"4","name":"FINCHES"}],"games":[]},`, 1)
		team, err := from(raw).Team(t.Context(), "4", checked)
		if !tt.shown {
			if !errors.Is(err, ErrNone) {
				t.Errorf("%s: %+v, %v", tt.name, team, err)
			}
			continue
		}
		if err != nil || len(team.Games) != 1 || !team.CheckedAt.Equal(checked.Add(-5*24*time.Hour)) || team.Division.Name != "Coed D" {
			t.Errorf("%s: %+v, %v", tt.name, team, err)
		}
	}
}

// An older list of another division changes nothing but the date.
func TestTheOwnOrNewestDivisionDescribesTheTeam(t *testing.T) {
	raw := `{"version":1,"divisions":[
		{"id":"100","name":"Coed B","season":176,"game_minutes":35,"checked_at":"2027-01-15T08:00:02Z","teams":[{"id":"1","name":"ROVERS"}],
		 "games":[{"id":"10","start":"2027-01-20T19:00:00","field":"1","home_id":"1","home":"ROVERS","away_id":"4","away":"FINCHES"}]},
		{"id":"101","name":"Coed C","season":175,"game_minutes":null,"checked_at":"2027-01-13T08:00:02Z","teams":[],
		 "games":[{"id":"21","start":"2027-01-21T19:00:00","field":"2","home_id":"1","home":"OLD ROVERS","away_id":"4","away":"OLD FINCHES"}]}]}`
	for id, name := range map[string]string{"1": "ROVERS", "4": "FINCHES"} {
		team, err := from(raw).Team(t.Context(), id, checked)
		if err != nil || len(team.Games) != 2 || team.Name != name || team.Season != "176" || team.GameLength != 35*time.Minute {
			t.Errorf("%s: %+v, %v", id, team, err)
		}
	}
}

func TestAGameLengthWithAFractionSpoilsNothing(t *testing.T) {
	raw := strings.Replace(sample(t), `"game_minutes": 35`, `"game_minutes": 35.5`, 1)
	team, err := from(raw).Team(t.Context(), "500001", checked)
	if err != nil || team.GameLength != 35*time.Minute+30*time.Second {
		t.Errorf("%v, %v", team.GameLength, err)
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
