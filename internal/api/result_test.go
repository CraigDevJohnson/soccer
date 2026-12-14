package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/CraigDevJohnson/soccer/internal/calendar"
	"github.com/CraigDevJohnson/soccer/internal/league"
)

func leagueAnswer(t *testing.T, body string) http.Handler {
	t.Helper()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/teams/222222" {
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(src.Close)
	h, _ := newServer(t, league.NewClient(src.URL), fakeDirectory{})
	return h
}

func checkResult(t *testing.T, h http.Handler, path string, want map[string]any) {
	t.Helper()
	rec := do(t, h, "GET", path, "")
	body := decode[struct{ Games []map[string]any }](t, rec)
	if rec.Code != http.StatusOK || len(body.Games) != 1 {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}
	got, present := body.Games[0]["result"]
	if present != (want != nil) || (present && !reflect.DeepEqual(got, want)) {
		t.Errorf("%s: result = %v, want %v", path, got, want)
	}
}

func TestPlayedGame(t *testing.T) {
	body, err := os.ReadFile("../league/testdata/team-played.json")
	if err != nil {
		t.Fatal(err)
	}
	h := leagueAnswer(t, string(body))
	checkResult(t, h, "/teams/222222", map[string]any{"for": 7.0, "against": 5.0, "outcome": "won"})
	checkResult(t, h, "/schedule?team=222222", nil)
	const choice = `{"team_ids":["222222"],"included":["9100003"]}`
	const title = "KICKERS 7-5 ROVERS - Field 1"
	const description = "Field 1\nROVERS vs KICKERS\nLet's Play Soccer, Boise\nFinal: ROVERS 5, KICKERS 7"
	google := decode[struct{ Events []calendar.GoogleEvent }](t, do(t, h, "POST", "/events", choice)).Events
	if len(google) != 1 || google[0].Summary != title || google[0].Description != description {
		t.Errorf("Google events = %+v", google)
	}
	link := decode[struct{ Token string }](t, do(t, h, "POST", "/links", choice))
	feed := decode[feedBody](t, do(t, h, "POST", "/feeds", `{"teams":[["222222"]]}`))
	for route, ics := range map[string]string{
		"download": do(t, h, "POST", "/calendar", choice).Body.String(),
		"link":     do(t, h, "GET", "/links/"+link.Token+".ics", "").Body.String(),
		"feed":     feed.Calendar,
	} {
		unfolded := strings.ReplaceAll(ics, "\r\n ", "")
		for _, line := range []string{
			"UID:game-9100003@soccer.craigdevjohnson.com",
			"DTSTART;TZID=America/Denver:20260926T090000",
			"SUMMARY:" + title,
			`DESCRIPTION:Field 1\nROVERS vs KICKERS\nLet's Play Soccer\, Boise\nFinal: ROVERS 5\, KICKERS 7`,
		} {
			if !strings.Contains(unfolded, line+"\r\n") {
				t.Errorf("%s missing %q in %s", route, line, unfolded)
			}
		}
	}
}

func TestResultsAreOptional(t *testing.T) {
	const row = `{"team":{"team_name":"KICKERS"},"games":[{"UGameID":12345,"Field":1,
		"SchedGameDateTime":"2026-10-%sT12:00:00Z","home_team":{"team_name":"KICKERS"},
		"visitor_team":{"team_name":"OWLS"}%s}]}`
	const choice = `{"team_ids":["222222"],"since":"2026-10-01T00:00:00Z"}`
	render := func(day, field string) string {
		t.Helper()
		h := leagueAnswer(t, fmt.Sprintf(row, day, field))
		checkResult(t, h, "/teams/222222", nil)
		rec := do(t, h, "POST", "/calendar", choice)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SUMMARY:KICKERS vs OWLS - Field 1") {
			t.Fatalf("day %s %s: %d %s", day, field, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	played := render("09", "")
	for _, value := range []string{"null", `""`, `"   "`, `{}`, `true`, `1e999`} {
		if render("09", `,"result":`+value) != played {
			t.Errorf("result %s changed the event", value)
		}
	}
	for _, day := range []string{"10", "11"} {
		baseline := render(day, "")
		for _, value := range []string{`"5 - 3"`, `"Forfeit"`} {
			if render(day, `,"result":`+value) != baseline {
				t.Errorf("day %s result %s changed the event", day, value)
			}
		}
	}
	for _, result := range []string{"Forfeit", "5 - 3 OT", "+5 - 3", " Match  abandoned ", "99999999999999999999 - 3"} {
		file := render("09", fmt.Sprintf(`,"result":%q`, result))
		if !strings.Contains(strings.ReplaceAll(file, "\r\n ", ""), `\nResult: `+result+"\r\n") {
			t.Errorf("missing result %q in %s", result, file)
		}
	}
	text := render("09", `,"result":"Forfeit, rain; A\\B\r\nSUMMARY:late"`)
	if !strings.Contains(strings.ReplaceAll(text, "\r\n ", ""), `\nResult: Forfeit\, rain\; A\\B\nSUMMARY:late`+"\r\n") {
		t.Errorf("text result: %q", text)
	}
	h := leagueAnswer(t, fmt.Sprintf(row, "09", `,"result":" 0\u00a0-\t0 "`))
	checkResult(t, h, "/teams/222222", map[string]any{"for": 0.0, "against": 0.0, "outcome": "drew"})
	if file := do(t, h, "POST", "/calendar", choice); !strings.Contains(file.Body.String(), "SUMMARY:KICKERS 0-0 OWLS - Field 1") {
		t.Errorf("draw: %s", file.Body)
	}
}

func TestResultOrder(t *testing.T) {
	won := map[string]any{"for": 5.0, "against": 3.0, "outcome": "won"}
	lost := map[string]any{"for": 3.0, "against": 5.0, "outcome": "lost"}
	for _, tc := range []struct {
		name, home, away, homeID, awayID, title string
		result                                  map[string]any
	}{
		{"home by ID", "FC", "KICKERS", "222222", "111111", "FC 5-3 KICKERS", won},
		{"away by ID", "KICKERS", "FC", "111111", "222222", "FC 3-5 KICKERS", lost},
		{"away by name", "OWLS", "kickers", "", "", "kickers 3-5 OWLS", lost},
		{"same name", "KICKERS", "KICKERS", "", "", "KICKERS 5-3 KICKERS", nil},
		{"same name with IDs", "KICKERS", "KICKERS", "111111", "222222", "KICKERS 3-5 KICKERS", lost},
		{"neither name", "OWLS", "ROVERS", "", "", "OWLS 5-3 ROVERS", nil},
		{"ambiguous IDs", "OWLS", "KICKERS", "222222", "222222", "OWLS 5-3 KICKERS", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			game := league.Game{
				ID: "12345", Start: at(9, 12), Field: "1",
				Home: tc.home, Away: tc.away, HomeID: tc.homeID, AwayID: tc.awayID,
				Result: league.Result{Score: &league.Score{Home: 5, Away: 3}},
			}
			h, _ := newServer(t, sessionTeams{
				"222222": {Name: " Kickers ", Games: []league.Game{game}},
				"111111": {Name: tc.home, Games: []league.Game{game}},
			}, fakeDirectory{})
			checkResult(t, h, "/teams/222222", tc.result)
			for ids, title := range map[string]string{
				`["222222"]`:          tc.title,
				`["222222","111111"]`: tc.home + " 5-3 " + tc.away,
			} {
				rec := do(t, h, "POST", "/calendar", `{"team_ids":`+ids+`,"included":["12345"]}`)
				if !strings.Contains(rec.Body.String(), "SUMMARY:"+title+" - Field 1\r\n") {
					t.Errorf("%s: want %q in %s", ids, title, rec.Body)
				}
			}
		})
	}
}
