import io
import json
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import patch

from scripts.boise_collect import last_known
from scripts.boise_collect.collector import Response
from scripts.boise_collect.hosted import ACTIVE, WORKER
from scripts.boise_collect.last_known import KEY
from scripts.boise_collect.tests.test_collector import DAY, response
from scripts.boise_collect.tests.test_hosted_worker import HostedCase


# The backend's tests read this file, so the two sides cannot drift apart.
SAMPLE = Path(__file__).parents[3] / "internal/lastknown/testdata/last-known-games.json"

# The worker tests' clock reads 2027-01-15 01:00 in Boise.
PLAYED, COMING, LATER = "2027-01-10T19:00:00", "2027-01-20T19:00:00", "2027-01-27T18:15:00"


def side(ident):
    return {"UTeamID": ident, "FacilityID": 4, "UDivSeasonID": 100, "Season": 176, "team_name": f"TEAM {ident}",
            "Color": "BLUE", "division_name": "Coed B", "div_code": "CB", "Dropped": False, "UCoachID": 777001}


def game(ident, start, home=500001, away=500002):
    return {"UGameID": ident, "UTeam1": home, "UTeam2": away, "FacilityID": 4, "Field": 3, "result": None,
            "SchedGameDateTime": start + ".000Z", "home_team": side(home), "visitor_team": side(away)}


def division(*games):
    return response({"division_season": {"UDivSeasonID": 100, "FacilityID": 4, "Season": 176, "GameLength": 35},
                     "games": list(games), "teams": None,
                     "player_standings": [{"UPlayerID": 888001, "UDivSeasonID": 100, "UTeamID": 500001,
                                           "FacilityID": 4, "goals": 9}]})


class LastKnownTests(HostedCase):
    """What the worker leaves for the calendar backend."""

    def refresh(self, answer, through=DAY, days=1):
        self.responses = [response([{"UDivSeasonID": 100}]), response({"data": {}}), answer]
        return self.invoke({"operation": "refresh", "through": through, "days": days, "budget": 3})

    def file(self):
        return self.objects.read(KEY)[0]

    def games(self):
        return [g["id"] for d in self.file()["divisions"] for g in d["games"]]

    def test_a_refresh_leaves_the_coming_games_and_when_they_were_checked(self):
        done = self.refresh(division(game(1, PLAYED), game(3, LATER), game(2, COMING)))
        self.assertEqual(done["status"], "completed")
        value = self.file()
        self.assertEqual((value["version"], value["generation"]), (1, done["generation"]))
        (only,) = value["divisions"]
        self.assertEqual((only["id"], only["name"], only["code"], only["season"], only["game_minutes"]),
                         ("100", "Coed B", "CB", 176, 35))
        self.assertRegex(only["checked_at"], r"^2027-01-15T08:00:\d\d\+00:00$")
        self.assertEqual(only["teams"], [{"id": "500001", "name": "TEAM 500001"}, {"id": "500002", "name": "TEAM 500002"}])
        self.assertEqual(only["games"][0], {"id": "2", "start": COMING, "field": "3", "home_id": "500001",
                                            "home": "TEAM 500001", "away_id": "500002", "away": "TEAM 500002"})
        self.assertEqual(self.games(), ["2", "3"])

    def test_it_is_the_file_the_backend_reads(self):
        self.refresh(division(game(1, PLAYED), game(3, LATER), game(2, COMING)))
        self.assertEqual({**self.file(), "generation": "0" * 64}, json.loads(SAMPLE.read_text()))

    def test_a_team_the_league_gives_no_division_keeps_its_games(self):
        # The backend finds a Team by its games, listed under teams or not.
        unplaced = game(2, COMING)
        for name in ("home_team", "visitor_team"):
            unplaced[name] = {**unplaced[name], "UDivSeasonID": 0}
        self.refresh(division(unplaced))
        (only,) = self.file()["divisions"]
        self.assertEqual((only["teams"], self.games()), ([], ["2"]))
        self.assertEqual((only["games"][0]["home_id"], only["games"][0]["home"]), ("500001", "TEAM 500001"))

    def test_it_holds_no_coach_player_or_result(self):
        self.refresh(division(game(1, PLAYED), game(2, COMING)))
        text = json.dumps(self.file())
        for private in ("777001", "888001", "coach", "player", "result", "goals", "evidence"):
            self.assertNotIn(private, text)

    def test_a_game_the_league_took_off_the_list_goes(self):
        self.refresh(division(game(2, COMING), game(3, LATER)))
        self.advance(86400)
        self.refresh(division(game(3, LATER)), through="2010-09-27")
        self.assertEqual(self.games(), ["3"])

    def test_a_failed_division_keeps_its_games_and_its_older_check(self):
        self.refresh(division(game(2, COMING)))
        checked = self.file()["divisions"][0]["checked_at"]
        self.advance(86400)
        done = self.refresh(Response(404, b""), through="2010-09-27")
        self.assertEqual(done["status"], "completed_with_gaps")
        self.assertEqual(self.file()["generation"], done["generation"])
        self.assertEqual((self.games(), self.file()["divisions"][0]["checked_at"]), (["2"], checked))

    def test_an_unfinished_refresh_leaves_the_last_file(self):
        self.refresh(division(game(2, COMING)))
        before = self.objects.read(KEY)
        self.advance(86400)
        self.responses = [response([{"UDivSeasonID": 100}])]
        paused = self.invoke({"operation": "refresh", "through": "2010-09-27", "days": 1, "budget": 1})
        self.assertEqual(paused["status"], "paused_budget")
        self.assertEqual(self.objects.read(KEY), before)

    def test_an_invocation_lost_at_any_write_still_leaves_the_file(self):
        for lost in (ACTIVE, KEY, WORKER):
            with self.subTest(lost=lost):
                self.setUp()
                self.objects.after_write = lambda key, value: key == lost and (
                    lost != WORKER or value["status"] == "publishing")
                with self.assertRaisesRegex(RuntimeError, "lost response"):
                    self.refresh(division(game(2, COMING)))
                done = self.invoke({"operation": "resume"})
                self.assertEqual((done["status"], self.games()), ("completed", ["2"]))
                self.assertEqual(self.file()["generation"], self.objects.read(ACTIVE)[0]["generation"])
                self.assertEqual(len(self.events), 3)

    def test_a_file_too_large_to_write_does_not_hold_up_the_archive(self):
        logs = io.StringIO()
        with patch.object(last_known, "publish", side_effect=ValueError("too large")), redirect_stdout(logs):
            done = self.refresh(division(game(2, COMING)))
        self.assertEqual(done["status"], "completed")
        self.assertEqual(json.loads(logs.getvalue())["reason"], "last_known_games")

