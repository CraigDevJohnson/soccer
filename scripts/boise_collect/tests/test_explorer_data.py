"""Read-only explorer behavior over a small archive with crossover and missing data."""

from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
from copy import deepcopy
from datetime import date, datetime, timedelta
import hashlib
import json
from pathlib import Path
import sqlite3
import sys
import tempfile
import unittest
from unittest.mock import patch

from scripts.boise_collect.explorer_data import Archive, QueryError, RecordNotFound
from scripts.boise_collect.model import parse_response
from scripts.boise_collect.report import write_report
from scripts.boise_collect.store import Store


DAY = "2010-09-26"


def team(ident, division, season, name):
    return {"UTeamID": ident, "FacilityID": 4, "UDivSeasonID": division,
            "Season": season, "team_name": name, "division_name": f"League {division}"}


TEAMS = {
    31: team(31, 11, 75, "Repeated name"),
    32: team(32, 12, 76, "Opponent"),
    33: team(33, 13, 75, "Repeated name"),
}


def game(ident=101, home=31, away=32, hour=10, result="2 - 1"):
    return {"UGameID": ident, "FacilityID": 4, "UTeam1": home, "UTeam2": away,
            "SchedGameDateTime": f"{DAY}T{hour:02}:00:00.000Z", "schedGameEndTime": None,
            "Field": 1, "result": result, "winner_id": None,
            "home_team": deepcopy(TEAMS[home]), "visitor_team": deepcopy(TEAMS[away])}


def division(ident, goals, result="2 - 1"):
    own = 31 if ident == 11 else 32
    season, season_id = (75, 327) if ident == 11 else (76, 328)
    leaders = [{"UDivSeasonID": ident, "UTeamID": own, "UPlayerID": 7,
                "goals": goals, "assists": 1, "points": goals + 1}]
    if ident == 12:
        leaders.append({"UDivSeasonID": ident, "UTeamID": own, "UPlayerID": 8,
                        "goals": None, "assists": 0, "points": 0})
    return {"division_name": None,
            "division_season": {"UDivSeasonID": ident, "FacilityID": 4, "UDivisionID": ident + 200,
                                "season_id": season_id, "Season": season, "NumGames": 1,
                                "GameLength": 50, "est_start_date": "1910-01-01T00:00:00Z"},
            "games": [game(result=result)],
            "teams": [{**deepcopy(TEAMS[own]), "gamesplayed": 1, "wins": 1, "losses": 0,
                       "ties": 0, "goalsfor": 2, "goalsagainst": 1, "points": goals, "position": 1}],
            "player_standings": leaders, "win_point": 10, "tie_point": 5, "loss_point": 0, "goal_point": 5}


SYNTHETIC_GAMES = 10_000
SPARSE_TEAM = "777"
ABSENT_TEAM = "779"
BROAD_TEAM = "31"
RECURRING_TEAM = "6000"
TIED_GAME_IDS = (999, 1000)


def synthetic_archive(root):
    now = 0.0
    with closing(Store(root, "http://127.0.0.1:12345")) as store:
        store.queue_interval(date.fromisoformat(DAY), date.fromisoformat(DAY))
        day = {"data": {"1": [{"game": game(), "field": 1}, {"game": game(102, 33, 31, 11, ""), "field": 1}]}}
        for kind, key, body in (("day", DAY, day), ("division", "11", division(11, 2)), ("division", "12", division(12, 3))):
            now += 1
            attempt = store.start_attempt(kind, key, now)
            raw = json.dumps(body).encode()
            store.succeed(attempt, parse_response(kind, key, body), hashlib.sha256(raw).hexdigest(), now)
        snapshot = store.conn.execute("SELECT snapshot_id FROM games WHERE id='101'").fetchone()[0]
        rows = []
        for i in range(SYNTHETIC_GAMES - 2):
            ident = 200 + i
            day = date(2010, 1, 1) + timedelta(days=i % (3 * 365))
            start = f"{day}T09:00:00"
            home, away = str(5000 + i % 150), str(5150 + i % 150)
            if i % 97 == 0:
                start = None
            if i % 5 == 0:
                home, away = BROAD_TEAM, "32" if i % 10 == 0 else "33"
            elif i % 40 == 1:
                home = RECURRING_TEAM
            if ident in TIED_GAME_IDS:
                home, start = SPARSE_TEAM, "2011-06-15T09:00:00"
            unscored = ident == TIED_GAME_IDS[0] or i % 7 == 0
            scores = (None, None, "") if unscored else (2, 1, "2 - 1")
            rows.append((str(ident), home, away, start, *scores, snapshot, json.dumps({"field": 1 + i % 6})))
        with store.conn:
            store.conn.executemany(
                "INSERT INTO games(id,facility_id,home_id,away_id,start_local,home_score,away_score,result,"
                "winner_id,snapshot_id,data_json) VALUES (?,4,?,?,?,?,?,?,NULL,?,?)", rows)


class CountingOrder(list):
    def __init__(self, ids):
        super().__init__(ids)
        self.visits = 0

    def __iter__(self):
        for ident in super().__iter__():
            self.visits += 1
            yield ident


class TouchedItems(dict):
    def __init__(self, items):
        super().__init__(items)
        self.touched = set()

    def __getitem__(self, ident):
        self.touched.add(ident)
        return super().__getitem__(ident)

    def get(self, ident, default=None):
        self.touched.add(ident)
        return super().get(ident, default)


class ExplorerDataTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name)
        self.now = 100.0
        self.store = Store(self.root, "http://127.0.0.1:12345")
        self.store.queue_interval(date.fromisoformat(DAY), date.fromisoformat(DAY))
        body = {"data": {"1": [
            {"game": game(), "field": 1, "duration": 50, "end": DAY + "T10:50:00.000Z"},
            {"game": game(102, 33, 31, 11, ""), "field": 1, "duration": 50, "end": DAY + "T11:50:00.000Z"},
        ]}}
        self.succeed("day", DAY, body)
        self.succeed("division", "11", division(11, 2))
        self.succeed("division", "12", division(12, 3))
        self.store.requeue("division", "11")
        self.succeed("division", "11", division(11, 5))
        attempt = self.store.start_attempt("division", "13", self.now)
        self.store.fail(attempt, "failed", 500, "http_500", None, None, self.now)
        self.store.close()
        write_report(self.root, self.root / "reports")
        self.archive = Archive(self.root)

    def tearDown(self):
        self.temporary.cleanup()

    def succeed(self, kind, key, body):
        self.now += 1
        attempt = self.store.start_attempt(kind, key, self.now)
        raw = json.dumps(body).encode()
        self.store.succeed(attempt, parse_response(kind, key, body), hashlib.sha256(raw).hexdigest(), self.now)

    def hashes(self):
        return {str(path.relative_to(self.root)): hashlib.sha256(path.read_bytes()).hexdigest()
                for path in [self.root / "collector.sqlite3", *sorted((self.root / "evidence").glob("*.json"))]}

    def replace_evidence(self, snapshot, raw):
        digest = hashlib.sha256(raw).hexdigest()
        relative = f"evidence/{digest}.json"
        (self.root / relative).write_bytes(raw)
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db, db:
            db.execute("UPDATE snapshots SET evidence_path=?,evidence_sha256=? WHERE id=?",
                       (relative, digest, snapshot))

    def test_top_level_array_cannot_supply_snapshot_metadata(self):
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db:
            snapshot = db.execute("SELECT last_success_snapshot_id FROM resources "
                                  "WHERE kind='division' AND key='11'").fetchone()[0]
        self.replace_evidence(snapshot, b'[{"UTeamID":31,"Dropped":true}]')
        self.archive.reload()
        self.assertNotIn("dropped", self.archive.detail("teams", "31")["item"]["metadata"])
        coverage = self.archive.coverage()
        self.assertEqual(coverage["snapshot_evidence"], {
            "failed": [{"snapshot_id": snapshot, "kind": "division", "key": "11", "reason": "invalid_document"}],
            "unchecked": [],
        })
        self.assertEqual(coverage["metadata_evidence_issues"], 1)
        self.assertEqual(self.archive.detail("games", "101")["item"]["home_score"], 2)

    def test_deep_evidence_metadata_respects_the_decoder_and_document_order(self):
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db:
            snapshot = db.execute("SELECT last_success_snapshot_id FROM resources "
                                  "WHERE kind='division' AND key='11'").fetchone()[0]
        depth = sys.getrecursionlimit() + 10
        first = b'{"UTeamID":31,"div_code":"first"}'
        deep = b'{"nest":' * depth + b'{"UTeamID":31,"Dropped":true,"div_code":"deep"}' + b'}' * depth
        last = b'{"UTeamID":31,"div_code":"last"}'
        raw = b'{"first":' + first + b',"items":[' + deep + b',' + last + b']}'
        self.replace_evidence(snapshot, raw)
        self.archive.reload()
        issues = self.archive.coverage()["snapshot_evidence"]
        metadata = self.archive.detail("teams", "31")["item"]["metadata"]
        try:
            json.loads(raw)
        except RecursionError:
            # Some supported Python versions enforce their recursion limit in the decoder.
            self.assertEqual([issue["reason"] for issue in issues["failed"]], ["invalid_json"])
            self.assertNotIn("div_code", metadata)
            self.assertNotIn("dropped", metadata)
        else:
            self.assertEqual(issues, {"failed": [], "unchecked": []})
            self.assertIs(metadata["dropped"], True)
            self.assertEqual(metadata["div_code"], "last")

    def test_read_limit_and_failures_apply_to_the_last_success_per_source(self):
        with closing(Store(self.root, "http://127.0.0.1:12345")) as store:
            store.requeue("division", "11")
            attempt = store.start_attempt("division", "11", 300)
            store.fail(attempt, "failed", 503, "http_503", None, None, 301)
            previous, latest = store.conn.execute(
                "SELECT id,evidence_path FROM snapshots WHERE kind='division' AND key='11' ORDER BY id")
            day = store.conn.execute("SELECT id,evidence_path FROM snapshots WHERE kind='day'").fetchone()
        (self.root / previous["evidence_path"]).unlink()
        raw = b'{"team":{"UTeamID":31,"Dropped":true}}'.ljust(16 * 1024 * 1024)
        self.replace_evidence(latest["id"], raw)
        self.archive.reload()
        self.assertEqual(self.archive.coverage()["snapshot_evidence"], {"failed": [], "unchecked": []})
        self.assertIs(self.archive.detail("teams", "31")["item"]["metadata"]["dropped"], True)

        self.replace_evidence(latest["id"], raw + b" ")
        (self.root / day["evidence_path"]).unlink()
        self.archive.reload()
        coverage = self.archive.coverage()
        self.assertEqual(coverage["snapshot_evidence"], {
            "failed": [{"snapshot_id": day["id"], "kind": "day", "key": DAY, "reason": "missing_file"}],
            "unchecked": [{"snapshot_id": latest["id"], "kind": "division", "key": "11",
                           "reason": "size_limit_exceeded"}],
        })
        self.assertEqual(coverage["metadata_evidence_issues"], 2)
        self.assertIn("13", [gap["key"] for gap in coverage["resource_gaps"] if gap["kind"] == "division"])
        self.assertNotIn("dropped", self.archive.detail("teams", "31")["item"]["metadata"])
        item = self.archive.detail("divisions", "11")
        self.assertEqual(item["item"]["metadata"]["game_minutes"], 50)
        self.assertEqual(item["standings"][0]["games_played"], 1)

    def test_archive_wide_report_verdict_has_its_own_scope_and_freshness(self):
        path = self.root / "reports" / "coverage.json"
        generated_at = json.loads(path.read_bytes())["generated_at"]
        self.assertEqual(self.archive.coverage()["archive_report"], {
            "status": "current", "generated_at": generated_at, "evidence_complete": True})
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db:
            old = db.execute("SELECT evidence_path FROM snapshots WHERE kind='division' AND key='11' "
                             "ORDER BY id LIMIT 1").fetchone()[0]
        (self.root / old).unlink()
        write_report(self.root, path.parent)
        generated_at = json.loads(path.read_bytes())["generated_at"]
        self.archive.reload()
        coverage = self.archive.coverage()
        self.assertEqual(coverage["snapshot_evidence"], {"failed": [], "unchecked": []})
        self.assertEqual(coverage["archive_report"], {
            "status": "current", "generated_at": generated_at, "evidence_complete": False})
        self.assertIs(coverage["evidence_complete"], False)

        with closing(Store(self.root, "http://127.0.0.1:12345")) as store:
            store.requeue("division", "11")
        self.archive.reload()
        coverage = self.archive.coverage()
        self.assertEqual(coverage["archive_report"], {
            "status": "stale", "generated_at": generated_at, "evidence_complete": False})
        self.assertIsNone(coverage["evidence_complete"])
        self.assertIsNone(coverage["scoring_discrepancies"])

    def test_missing_or_unreadable_report_keeps_explorer_evidence_visible(self):
        path = self.root / "reports" / "coverage.json"
        report = json.loads(path.read_bytes())
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db:
            relative = db.execute("SELECT evidence_path FROM snapshots WHERE kind='day'").fetchone()[0]
        (self.root / relative).unlink()
        path.unlink()
        cases = [
            ("missing", None), ("unreadable", b"{"), ("unreadable", b"[]"), ("unreadable", b"{}"),
            ("unreadable", json.dumps({**report, "inventory": []}).encode()),
            ("unreadable", json.dumps({**report, "discrepancies": [None]}).encode()),
            ("unreadable", json.dumps({**report, "coverage": {"by_year": [None]}}).encode()),
            ("unreadable", json.dumps({**report, "generated_at": "2026-12-01T04:00:00"}).encode()),
        ]
        for status, raw in cases:
            with self.subTest(status=status, size=len(raw) if raw else None):
                if raw is not None:
                    path.write_bytes(raw)
                self.archive.reload()
                coverage = self.archive.coverage()
                self.assertEqual(coverage["archive_report"], {
                    "status": status, "generated_at": None, "evidence_complete": None})
                self.assertFalse(coverage["report_fresh"])
                self.assertIsNone(coverage["evidence_complete"])
                self.assertEqual([issue["reason"] for issue in coverage["snapshot_evidence"]["failed"]],
                                 ["missing_file"])
                self.assertEqual(self.archive.overview()["counts"]["games"], 2)
                if raw is None:
                    self.assertFalse(path.exists())
                else:
                    self.assertEqual(path.read_bytes(), raw)

    def test_global_games_include_daily_only_facts_and_either_crossover_participant(self):
        self.assertEqual(self.archive.overview()["counts"], {"games": 2, "teams": 3, "players": 2, "sessions": 2, "divisions": 3})
        self.assertEqual(self.archive.list_items("games", {})["total"], 2)
        self.assertEqual(self.archive.list_items("games", {"session": "327"})["total"], 2)
        self.assertEqual(self.archive.list_items("games", {"session": "328"})["total"], 1)
        self.assertEqual(self.archive.list_items("games", {"division": "13"})["items"][0]["id"], "102")
        self.assertEqual(self.archive.list_items("games", {"team": "33"})["total"], 1)
        missing = self.archive.detail("divisions", "13")
        self.assertFalse(missing["item"]["details_available"])
        self.assertEqual(missing["item"]["session_id"], "327")
        self.assertEqual(missing["item"]["session_number"], 75)
        self.assertEqual(missing["item"]["game_count"], 1)
        self.assertEqual(missing["standings"], [])
        self.assertEqual(self.archive.detail("sessions", "327")["item"]["division_count"], 2)

    def test_team_filter_uses_game_ids_when_registration_metadata_is_missing(self):
        sparse = game(103)
        del sparse["home_team"], sparse["visitor_team"]
        sparse.update(UTeam1=41, UTeam2=42)
        body = {"data": {"1": [{"game": sparse, "field": 1}]}}
        with closing(Store(self.root, "http://127.0.0.1:12345")) as store:
            store.requeue("day", DAY)
            attempt = store.start_attempt("day", DAY, 300)
            store.succeed(attempt, parse_response("day", DAY, body), "c" * 64, 301)
        self.archive.reload()
        self.assertEqual(self.archive.list_items("games", {})["total"], 3)
        for participant in ("41", "42"):
            with self.subTest(participant=participant):
                matches = self.archive.list_items("games", {"team": participant})
                self.assertEqual([item["id"] for item in matches["items"]], ["103"])

    def test_archive_opens_without_sqlite_extension_loading_support(self):
        class NoExtensionSupport(sqlite3.Connection):
            @property
            def enable_load_extension(self):
                raise AttributeError("SQLite extension loading unavailable")

        connect = sqlite3.connect
        with patch("scripts.boise_collect.explorer_data.sqlite3.connect",
                   side_effect=lambda *a, **kw: connect(*a, factory=NoExtensionSupport, **kw)):
            archive = Archive(self.root)
            self.assertEqual(archive.sql("SELECT COUNT(*) FROM games")["rows"], [[2]])
            with self.assertRaises(QueryError):
                archive.sql("DELETE FROM games")

    def test_names_use_verified_report_labels_and_dates_use_observations(self):
        self.assertEqual(self.archive.detail("divisions", "11")["item"]["name"], "League 11")
        session = self.archive.detail("sessions", "327")["item"]
        self.assertEqual((session["start_date"], session["end_date"]), (DAY, DAY))
        self.assertEqual(self.archive.list_items("sessions", {"year": "2010"})["total"], 2)
        self.assertEqual(self.archive.list_items("sessions", {"year": "1910"})["total"], 0)
        self.assertEqual(self.archive.overview()["years"], [2010])
        self.assertTrue(self.archive.coverage()["report_fresh"])

    def test_leaders_and_standings_use_latest_snapshots_without_appearance_claims(self):
        player = self.archive.detail("players", "7")
        self.assertEqual(player["item"]["entry_count"], 2)
        self.assertEqual(player["item"]["recorded_goals"], 8)
        self.assertEqual(player["item"]["team_count"], 2)
        self.assertEqual(player["item"]["session_count"], 2)
        self.assertNotIn("games", player)
        self.assertNotIn("name", player["item"])
        self.assertIn("appearances are unavailable", player["scope"])
        self.assertIsNone(self.archive.detail("players", "8")["item"]["recorded_goals"])
        team_detail = self.archive.detail("teams", "31")
        self.assertEqual(team_detail["standing"]["points"], 5)
        self.assertEqual([row["goals"] for row in team_detail["leaders"]], [5])
        self.assertEqual([row["id"] for row in team_detail["other_registrations"]], ["33"])
        self.assertIn("not established club continuity", team_detail["other_registrations_note"])
        self.assertEqual(self.archive.list_items("teams", {"player": "7"})["total"], 2)
        with self.assertRaises(QueryError):
            self.archive.list_items("games", {"player": "7"})

    def test_player_list_totals_follow_the_selected_entry_filters(self):
        selected = self.archive.list_items("players", {"session": "327"})
        self.assertEqual(selected["total"], 1)
        self.assertEqual(selected["items"][0]["recorded_goals"], 5)
        self.assertEqual(selected["items"][0]["entry_count"], 1)
        self.assertEqual(selected["items"][0]["session_count"], 1)
        self.assertEqual(self.archive.list_items("players", {"division": "12", "team": "31"})["total"], 0)
        self.assertEqual(self.archive.detail("players", "7")["item"]["recorded_goals"], 8)

    def test_filters_pagination_and_invalid_input_are_explicit(self):
        first = self.archive.list_items("games", {"limit": "1"})
        second = self.archive.list_items("games", {"limit": "1", "offset": "1"})
        self.assertEqual(first["total"], 2)
        self.assertNotEqual(first["items"][0]["id"], second["items"][0]["id"])
        self.assertEqual(self.archive.list_items("games", {"status": "unscored"})["items"][0]["id"], "102")
        self.assertEqual(self.archive.list_items("games", {"from": DAY, "to": DAY, "status": "scored"})["total"], 1)
        self.assertEqual(self.archive.list_items("teams", {"search": "repeated"})["total"], 2)
        self.assertEqual(self.archive.list_items("teams", {"search": "' OR 1=1 --"})["total"], 0)
        for params in ({"limit": "201"}, {"offset": "-1"}, {"year": "2010 OR 1"}, {"session": "327;DROP"},
                       {"from": "2010-02-30"}, {"from": "2011-01-01", "to": DAY}, {"status": "all"},
                       {"unknown": "x"}, {"limit": 2}):
            with self.subTest(params=params), self.assertRaises(QueryError):
                self.archive.list_items("games", params)
        with self.assertRaises(RecordNotFound):
            self.archive.detail("teams", "999")

    def test_head_to_head_counts_either_order_once_and_only_complete_scores(self):
        forfeit = dict(game(105, 32, 31, 14, "Forfeit"), winner_id=32)
        self.listing([game(), game(103, 32, 31, 12, "3 - 0"), game(104, 31, 32, 13, "1 - 1"), forfeit,
                      game(106, 31, 32, 15, ""), game(107, 33, 32, 16, "9 - 0")], 110)
        self.listing([game(103, 32, 31, 12, "3 - 0")], 111, key=12)
        self.archive.reload()
        page = self.archive.list_items("games", {"team": "31", "opponent": "32"})
        self.assertEqual([item["id"] for item in page["items"]], ["106", "105", "104", "103", "101"])
        self.assertTrue(all(item["home_session_id"] != item["away_session_id"] for item in page["items"]))
        self.assertEqual(page["head_to_head"], {
            "team": {"id": "31", "name": "Repeated name"}, "opponent": {"id": "32", "name": "Opponent"},
            "scored": 3, "unscored": 2, "won": 1, "lost": 1, "drew": 1, "goals_for": 3, "goals_against": 5})
        swapped = self.archive.list_items("games", {"team": "32", "opponent": "31"})
        self.assertEqual(swapped["items"], page["items"])
        self.assertEqual(swapped["head_to_head"], {
            "team": {"id": "32", "name": "Opponent"}, "opponent": {"id": "31", "name": "Repeated name"},
            "scored": 3, "unscored": 2, "won": 1, "lost": 1, "drew": 1, "goals_for": 5, "goals_against": 3})
        same_name = self.archive.list_items("games", {"team": "33", "opponent": "32"})
        self.assertEqual([item["id"] for item in same_name["items"]], ["107"])
        self.assertNotIn("head_to_head", self.archive.list_items("games", {"team": "31"}))

    def test_head_to_head_needs_two_distinct_registrations(self):
        for params in ({"opponent": "32"}, {"team": "31", "opponent": "31"}, {"team": "31", "opponent": "32 OR 1"},
                       {"team": "31", "opponent": ""}):
            with self.subTest(params=params), self.assertRaises(QueryError):
                self.archive.list_items("games", params)
        with self.assertRaises(QueryError):
            self.archive.list_items("players", {"team": "31", "opponent": "32"})
        empty = self.archive.list_items("games", {"team": "31", "opponent": "999"})
        self.assertEqual((empty["items"], empty["total"]), ([], 0))
        self.assertEqual(empty["head_to_head"], {
            "team": {"id": "31", "name": "Repeated name"}, "opponent": {"id": "999", "name": None},
            "scored": 0, "unscored": 0, "won": 0, "lost": 0, "drew": 0, "goals_for": 0, "goals_against": 0})

    def test_head_to_head_follows_the_loaded_snapshot_until_reload(self):
        params = {"team": "31", "opponent": "32"}
        before = self.archive.list_items("games", params)
        self.listing([game(result="1 - 4"), game(103, 32, 31, 12, "")], 110)
        self.assertEqual(self.archive.list_items("games", params), before)
        self.archive.reload()
        after = self.archive.list_items("games", params)
        self.assertEqual(after["total"], 2)
        summary = after["head_to_head"]
        self.assertEqual([summary[key] for key in ("scored", "unscored", "won", "lost", "drew")], [1, 1, 0, 1, 0])

    def test_every_list_names_the_loaded_snapshot_until_reload(self):
        def snapshots(archive):
            return {archive.list_items(kind, {"limit": "1"})["snapshot"]
                    for kind in ("sessions", "divisions", "teams", "players", "games")}
        before = snapshots(self.archive)
        self.assertEqual(len(before), 1)
        self.listing([game(), game(103, 32, 31, 12, "3 - 0")], 110)
        self.assertEqual(snapshots(self.archive), before)
        self.archive.reload()
        after = snapshots(self.archive)
        self.assertEqual(len(after), 1)
        self.assertNotEqual(after, before)
        self.archive.reload()
        self.assertNotIn(snapshots(self.archive), (before, after))

    def test_saved_timing_is_exposed_separately_from_the_latest_record(self):
        before = self.hashes()
        detail = self.archive.detail("games", "101")
        self.assertIsNone(detail["record"]["slot_end"])
        timing = detail["item"]["timing"]
        self.assertIsNone(timing["latest_slot_end"])
        self.assertEqual(timing["known_slot_end"], DAY + "T10:50:00.000Z")
        self.assertEqual(timing["known_slot_minutes"], 50)
        self.assertEqual(timing["provenance"], "earlier_observation")
        self.assertEqual(timing["sources"][0]["kind"], "day")
        self.assertEqual(self.archive.list_items("games", {"field": "1"})["total"], 2)
        self.assertEqual(self.archive.list_items("games", {"field": "2"})["total"], 0)
        with self.assertRaises(QueryError):
            self.archive.list_items("games", {"field": "1 OR 1"})
        self.assertEqual(before, self.hashes())

    def test_timing_conflicts_and_changed_fixtures_do_not_fill_missing_values(self):
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db:
            row = db.execute("SELECT data_json FROM game_observations WHERE game_id='101' AND snapshot_id=2").fetchone()
            changed = json.loads(row[0])
            changed.update(slot_end=DAY + "T10:45:00.000Z", slot_minutes=45)
            db.execute("UPDATE game_observations SET data_json=? WHERE game_id='101' AND snapshot_id=2", (json.dumps(changed),))
            db.commit()
        self.archive.reload()
        timing = self.archive.detail("games", "101")["item"]["timing"]
        self.assertEqual(timing["provenance"], "conflict")
        self.assertIsNone(timing["known_slot_end"])
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db:
            record = json.loads(db.execute("SELECT data_json FROM games WHERE id='101'").fetchone()[0])
            record["start_local"] = DAY + "T14:00:00"
            db.execute("UPDATE games SET data_json=? WHERE id='101'", (json.dumps(record),))
            db.commit()
        self.archive.reload()
        self.assertEqual(self.archive.detail("games", "101")["item"]["timing"]["provenance"], "unknown")

    def test_legacy_evidence_metadata_is_verified_and_has_sources(self):
        store = Store(self.root, "http://127.0.0.1:12345")
        body = division(11, 5)
        body["division_season"].update(DeadlineDate="2010-09-01", suppress_leaderboard=False)
        body["games"][0]["home_team"].update(Dropped=False, div_code="COED", Color="GREEN")
        store.requeue("division", "11")
        attempt = store.start_attempt("division", "11", 200)
        snapshot = store.succeed(attempt, parse_response("division", "11", body), "a" * 64, 201)
        with store.conn:
            record = json.loads(store.conn.execute("SELECT data_json FROM teams WHERE id='31'").fetchone()[0])
            for key in ("dropped", "div_code", "division_name"):
                record.pop(key, None)
            store.conn.execute("UPDATE teams SET data_json=? WHERE id='31'", (json.dumps(record),))
        store.close()
        self.archive.reload()
        team = self.archive.detail("teams", "31")["item"]
        self.assertIs(team["metadata"]["dropped"], False)
        self.assertEqual(team["metadata"]["div_code"], "COED")
        self.assertEqual(team["metadata_sources"]["dropped"]["snapshot_id"], snapshot)
        own = self.archive.detail("divisions", "11")["item"]
        self.assertEqual(own["metadata"]["deadline"], "2010-09-01")
        self.assertEqual(own["metadata"]["scoring_rules"]["win_point"], 10)
        self.assertTrue(own["metadata_warnings"])
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db:
            path = db.execute("SELECT evidence_path FROM snapshots WHERE id=?", (snapshot,)).fetchone()[0]
        (self.root / path).write_text('{}\n')
        self.archive.reload()
        self.assertEqual(self.archive.coverage()["metadata_evidence_issues"], 1)
        self.assertNotIn("dropped", self.archive.detail("teams", "31")["item"]["metadata"])

    def test_latest_duration_is_preserved_and_incompatible_old_end_is_rejected(self):
        store = Store(self.root, "http://127.0.0.1:12345")
        try:
            for minutes, expected_source, expected_end in ((60, "conflict", None),
                    (50, "earlier_observation", DAY + "T10:50:00.000Z")):
                store.requeue("day", DAY)
                body = {"data": {"1": [{"game": game(), "field": 1, "duration": minutes}]}}
                attempt = store.start_attempt("day", DAY, 400 - minutes)
                store.succeed(attempt, parse_response("day", DAY, body), "c" * 64, 401 - minutes)
                self.archive.reload()
                timing = self.archive.detail("games", "101")["item"]["timing"]
                self.assertEqual(timing["latest_slot_minutes"], minutes)
                self.assertEqual(timing["known_slot_minutes"], minutes)
                self.assertEqual(timing["known_slot_end"], expected_end)
                self.assertEqual(timing["provenance"], expected_source)
        finally:
            store.close()

    def test_catalog_entities_and_metadata_keep_detail_and_observation_scopes(self):
        store = Store(self.root, "http://127.0.0.1:12345")
        try:
            original = store.conn.execute("SELECT last_success_snapshot_id FROM resources WHERE kind='division' AND key='11'").fetchone()[0]
            store.queue_catalog()
            body = [{"UDivSeasonID": ident, "GameLength": 50, "NumGames": 8,
                     "team_fee": "625.00", "DeadlineDate": "2026-11-11",
                     "season": {"id": sid, "SeasonNumber": number, "StartDate": "1926-11-02",
                                "EndDate": "1927-01-03", "Open": True},
                     "division": {"UDivisionID": ident + 200, "DivisionName": "Catalog league",
                                  "DivisionCode": "C3", "DivClass": "COED", "PlayerType": "Adult",
                                  "Gender": "Coed", "Age": "O18"}}
                    for ident, sid, number in ((11, 327, 75), (44, 900, 177))]
            attempt = store.start_attempt("catalog", "upcoming", 300)
            snapshot = store.succeed(attempt, parse_response("catalog", "upcoming", body), "b" * 64, 301)
            store.begin_refresh("example-refresh", date.fromisoformat(DAY), date.fromisoformat(DAY), False, 302)
        finally:
            store.close()
        self.archive.reload()
        new = self.archive.detail("divisions", "44")["item"]
        self.assertFalse(new["details_available"])
        self.assertTrue(new["catalog_only"])
        self.assertEqual(new["game_count"], 0)
        self.assertEqual(new["metadata"]["code"], "C3")
        self.assertEqual(new["metadata"]["fees"]["team"], "625.00")
        self.assertEqual(new["metadata_sources"]["fees.team"]["snapshot_id"], snapshot)
        self.assertTrue(self.archive.detail("sessions", "900")["item"]["catalog_only"])
        session = self.archive.detail("sessions", "327")["item"]
        self.assertEqual(session["start_date"], DAY)
        self.assertEqual(session["metadata"]["raw_start"], "1926-11-02")
        self.assertTrue(session["metadata_warnings"])
        existing = self.archive.detail("divisions", "11")
        self.assertTrue(existing["item"]["details_available"])
        self.assertEqual(existing["standings"][0]["snapshot_id"], original)
        self.assertEqual(existing["item"]["metadata_sources"]["code"]["snapshot_id"], snapshot)
        self.assertEqual(self.archive.list_items("divisions", {"search": "O18"})["total"], 2)
        self.assertEqual(self.archive.overview()["catalog"]["division_count"], 2)
        job = self.archive.coverage()["freshness"]["refresh_job"]
        self.assertEqual((job["id"], job["status"], job["pending"], job["skipped"]),
                         ("example-refresh", "active", 3, 1))

    def test_known_source_game_dates_survive_a_sparse_detail_refresh(self):
        store = Store(self.root, "http://127.0.0.1:12345")
        try:
            snapshot = None
            for moment, include_dates in ((500, True), (510, False)):
                body = division(11, 5)
                if include_dates:
                    body["division_season"].update(FirstGameDate=DAY, LastGameDate=DAY)
                store.requeue("division", "11")
                attempt = store.start_attempt("division", "11", moment)
                current = store.succeed(attempt, parse_response("division", "11", body), "d" * 64, moment + 1)
                if include_dates:
                    snapshot = current
        finally:
            store.close()
        self.archive.reload()
        item = self.archive.detail("divisions", "11")["item"]
        self.assertEqual(item["metadata"]["first_game_date"], DAY)
        self.assertEqual(item["metadata"]["last_game_date"], DAY)
        self.assertEqual(item["metadata_sources"]["first_game_date"]["snapshot_id"], snapshot)

    def example(self, name, archive=None):
        archive = archive or self.archive
        examples = {ex["name"]: ex["sql"] for ex in archive.schema()["examples"]}
        self.assertIn(name, examples)
        result = archive.sql(examples[name])
        self.assertFalse(result["truncated"])
        for row in result["rows"]:
            self.assertTrue(all(value is None or isinstance(value, (int, float)) for value in row))
        return [dict(zip(result["columns"], row)) for row in result["rows"]]

    def listing(self, games, at, key=11):
        body = {**division(key, 2), "games": games}
        with closing(Store(self.root, "http://127.0.0.1:12345")) as store:
            store.requeue("division", str(key))
            attempt = store.start_attempt("division", str(key), at)
            store.succeed(attempt, parse_response("division", str(key), body), "a" * 64, at)

    def test_calendar_examples_on_the_archive_fixture(self):
        before = self.hashes()
        self.assertEqual(self.example("Calendar moves by game ID"), [
            dict(repeated_games=1, changed_start=0, changed_field=0, changed_either=0, moved_same_sides=0)])
        self.assertEqual(self.example("Missing listings and cancellation signals"), [
            dict(division_sources=2, repeated_sources=1, listing_pairs=1, games_with_followup=1, disappeared_games=0,
                 in_other_latest_list=0, nonnumeric_games=0, nonnumeric_results=0, field_cleared_games=0)])
        self.assertEqual(self.example("Game lengths and field gaps by Session"), [
            dict(session_rank=1, game_minutes=50, divisions=1, divisions_without_games=1, games=0, timed_field_games=0,
                 min_gap_in_division=None, min_gap_any_division=None),
            dict(session_rank=2, game_minutes=50, divisions=1, divisions_without_games=0, games=1, timed_field_games=1,
                 min_gap_in_division=None, min_gap_any_division=60)])
        self.assertEqual(self.example("Pending games and lead times"), [
            dict(observations=5, games=2, timed_at_first_sight=2, first_seen_before_kickoff=2, first_missing_field=0,
                 first_missing_side=0, first_pending=0, first_pending_share=0, pending_observations=0, ever_pending=0,
                 pending_at_or_after_kickoff=0, pending_without_utc=0, pending_before_kickoff=0,
                 median_lead_hours=None, p90_lead_hours=None)])
        self.assertEqual(before, self.hashes())

    def test_moves_count_each_id_once_and_ignore_newly_known_values(self):
        self.listing([game(hour=12), dict(game(102, 33, 31, 11), Field=2),
                      dict(game(103), Field=None, SchedGameDateTime=None), game(104)], 110)
        self.listing([game(), game(103), dict(game(104, 31, 33, hour=13), Field=2), game(105)], 111)
        self.assertEqual(self.example("Calendar moves by game ID"), [
            dict(repeated_games=4, changed_start=2, changed_field=2, changed_either=3, moved_same_sides=2)])

    def test_calendar_examples_with_no_observations(self):
        with tempfile.TemporaryDirectory() as root:
            Store(Path(root), "http://127.0.0.1:12345").close()
            archive = Archive(Path(root))
            [moves] = self.example("Calendar moves by game ID", archive)
            [drops] = self.example("Missing listings and cancellation signals", archive)
            [pending] = self.example("Pending games and lead times", archive)
            self.assertEqual(self.example("Game lengths and field gaps by Session", archive), [])
            self.assertEqual((moves["repeated_games"], drops["games_with_followup"], pending["games"]), (0, 0, 0))
            self.assertIsNone(pending["first_pending_share"])
            self.assertIsNone(pending["median_lead_hours"])
            self.assertIsNone(pending["p90_lead_hours"])

    def test_equivalent_field_values_and_formatted_scores_are_not_changes_or_markers(self):
        self.listing([game(result="0\u2009-\u20090")], 110)
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db, db:
            db.execute("UPDATE game_observations SET data_json=json_set(data_json, '$.field', 1) "
                       "WHERE snapshot_id=(SELECT id FROM snapshots WHERE fetched_at=110)")
        [moves] = self.example("Calendar moves by game ID")
        [drops] = self.example("Missing listings and cancellation signals")
        self.assertEqual((moves["changed_field"], drops["nonnumeric_games"]), (0, 0))

    def test_disappearances_include_empty_lists_and_keep_other_signals_separate(self):
        self.listing([game(103), game(106)], 112)
        self.listing([game(), game(103, result="0 - 0"), game(104, result="Postponed"),
                      dict(game(105), Field=None)], 109)
        self.listing([dict(game(), Field=None), game(103, result="Postponed"),
                      game(104, result="   "), game(105)], 109)
        self.listing([], 110)
        self.listing([game(), game(103)], 111)
        self.assertEqual(self.example("Missing listings and cancellation signals"), [
            dict(division_sources=2, repeated_sources=1, listing_pairs=6, games_with_followup=4, disappeared_games=4,
                 in_other_latest_list=1, nonnumeric_games=2, nonnumeric_results=1, field_cleared_games=1)])

    def test_last_four_sessions_distinguish_home_division_and_next_game_on_the_field(self):
        self.listing([game(hour=8), dict(game(103), SchedGameDateTime=DAY + "T08:50:00Z"),
                      dict(game(104, hour=8), Field=2), dict(game(105, hour=8), Field=None),
                      dict(game(106), SchedGameDateTime=None)], 110)
        self.listing([dict(game(107, 32, 31), SchedGameDateTime=DAY + "T08:20:00Z")], 111, key=12)
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db, db:
            db.executemany("INSERT INTO divisions(id,facility_id,season_number,game_minutes,snapshot_id,data_json) "
                           "VALUES (?,4,?,?,1,'{}')",
                           [(14, 80, 45), (15, 80, 45), (16, 79, None), (17, 74, 35), (18, None, 35)])
        self.assertEqual(self.example("Game lengths and field gaps by Session"), [
            dict(session_rank=1, game_minutes=45, divisions=2, divisions_without_games=2, games=0, timed_field_games=0,
                 min_gap_in_division=None, min_gap_any_division=None),
            dict(session_rank=2, game_minutes=None, divisions=1, divisions_without_games=1, games=0, timed_field_games=0,
                 min_gap_in_division=None, min_gap_any_division=None),
            dict(session_rank=3, game_minutes=50, divisions=1, divisions_without_games=0, games=1, timed_field_games=1,
                 min_gap_in_division=None, min_gap_any_division=30),
            dict(session_rank=4, game_minutes=50, divisions=1, divisions_without_games=0, games=5, timed_field_games=3,
                 min_gap_in_division=50, min_gap_any_division=20)])

    def test_simultaneous_starts_affect_both_divisions_on_the_field(self):
        self.listing([game(103, 32, 31)], 110, key=12)
        rows = self.example("Game lengths and field gaps by Session")
        self.assertEqual([(row["min_gap_in_division"], row["min_gap_any_division"]) for row in rows],
                         [(None, 0), (None, 0)])

    def test_pending_share_uses_first_sight_and_leads_exclude_backfill_and_kickoff(self):
        observed = datetime.fromisoformat(DAY + "T15:00:00Z").timestamp()
        games = [dict(game(200 + hour, hour=hour), Field=None) for hour in range(8, 15)]
        games[-1]["visitor_team"] = None
        games.extend([dict(game(215, hour=15), home_team=None), dict(game(216, hour=16), visitor_team=None),
                      game(217, hour=18), dict(game(218), SchedGameDateTime=None, Field=None),
                      dict(game(219, hour=17), Field=None), dict(game(220, hour=20), Field=None)])
        self.listing(games, observed)
        self.listing([dict(game(217, hour=18), Field=None), dict(game(208, hour=20), Field=None)], observed)
        self.assertEqual(self.example("Pending games and lead times"), [
            dict(observations=20, games=15, timed_at_first_sight=14, first_seen_before_kickoff=12, first_missing_field=9,
                 first_missing_side=3, first_pending=11, first_pending_share=11 / 15, pending_observations=13,
                 ever_pending=12, pending_at_or_after_kickoff=2, pending_without_utc=0, pending_before_kickoff=10,
                 median_lead_hours=5.5, p90_lead_hours=9)])

    def test_missing_utc_and_both_metadata_warnings_still_count_one_pending_game(self):
        self.listing([dict(game(103), home_team=None, visitor_team=None), game(1030)], 110)
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db, db:
            db.execute("UPDATE game_observations SET data_json=json_remove(data_json, '$.start_utc') "
                       "WHERE game_id='103'")
        [row] = self.example("Pending games and lead times")
        self.assertEqual((row["observations"], row["games"], row["first_pending_share"]), (7, 4, 0.25))
        self.assertEqual((row["pending_observations"], row["ever_pending"]), (1, 1))
        self.assertEqual((row["pending_without_utc"], row["pending_before_kickoff"]), (1, 0))
        self.assertIsNone(row["median_lead_hours"])
        self.assertIsNone(row["p90_lead_hours"])

    def test_first_seen_uses_fetch_time_and_counts_missing_participant_ids(self):
        self.listing([game(103), game(104)], 110)
        self.listing([game(103), game(104)], 109)
        with closing(sqlite3.connect(self.root / "collector.sqlite3")) as db, db:
            db.execute("UPDATE game_observations SET data_json=json_remove(data_json, "
                       "CASE game_id WHEN '103' THEN '$.home_id' ELSE '$.away_id' END) "
                       "WHERE snapshot_id IN (SELECT id FROM snapshots WHERE fetched_at=109)")
        [row] = self.example("Pending games and lead times")
        self.assertEqual((row["first_missing_side"], row["first_pending_share"]), (2, 0.5))

    def test_sql_is_read_only_and_schema_is_available(self):
        before = self.hashes()
        target = str(self.root / "unwanted.sqlite").replace("'", "''")
        statements = [
            "DELETE FROM games", "UPDATE games SET result='9 - 9'", "DROP TABLE games",
            "CREATE TABLE unwanted(id)", "PRAGMA query_only=OFF", "PRAGMA writable_schema=ON",
            f"ATTACH DATABASE '{target}' AS other", f"VACUUM INTO '{target}'",
            "SELECT load_extension('unwanted')", "SELECT 1; DELETE FROM games",
        ]
        for statement in statements:
            with self.subTest(statement=statement), self.assertRaises(QueryError):
                self.archive.sql(statement)
        result = self.archive.sql("SELECT count(*) AS games FROM games")
        self.assertEqual(result["columns"], ["games"])
        self.assertEqual(result["rows"], [[2]])
        self.assertFalse(result["truncated"])
        self.assertIn("games", {table["name"] for table in self.archive.schema()["tables"]})
        self.assertEqual(before, self.hashes())
        self.assertFalse((self.root / "unwanted.sqlite").exists())
        json.dumps(self.archive.sql("SELECT 1e999"), allow_nan=False)

    def test_sql_limits_rows_cells_output_and_execution_time(self):
        query = "WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<700) SELECT x FROM n"
        result = self.archive.sql(query)
        self.assertEqual(len(result["rows"]), 500)
        self.assertTrue(result["truncated"])
        for query in ("SELECT '" + "x" * 20_000 + "'", "SELECT printf('%100000s','x')", "SELECT zeroblob(2000000)", "SELECT '\ud800'"):
            with self.subTest(length=len(query)), self.assertRaises(QueryError):
                self.archive.sql(query)
        with patch("scripts.boise_collect.explorer_data.SQL_OUTPUT_LIMIT", 4096):
            result = self.archive.sql("WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<100) SELECT printf('%1000s','x') FROM n")
        self.assertTrue(result["truncated"])
        self.assertLessEqual(len(json.dumps(result).encode()), 4096)
        with patch("scripts.boise_collect.explorer_data.SQL_TIMEOUT", 0.01):
            with self.assertRaisesRegex(QueryError, "execution limit"):
                self.archive.sql("WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n) SELECT sum(x) FROM n")

    def test_sql_errors_explain_typos_but_keep_denials_and_paths_generic(self):
        for statement, expected in (
            ("SELECT game_cout FROM games", "no such column: game_cout"),
            ("SELECT id FROM gaems", "no such table: gaems"),
            ("SELECT FROM games", 'near "FROM": syntax error'),
        ):
            with self.subTest(statement=statement), self.assertRaises(QueryError) as raised:
                self.archive.sql(statement)
            self.assertIn(expected, str(raised.exception))
        with self.assertRaises(QueryError) as raised:
            self.archive.sql("SELECT " + "x" * 400 + " FROM games")
        self.assertLessEqual(len(str(raised.exception)), 240)
        for statement in ("DELETE FROM games", "SELECT load_extension('/private/hidden')",
                          'SELECT * FROM "/private/hidden.sqlite"'):
            with self.subTest(statement=statement), self.assertRaises(QueryError) as raised:
                self.archive.sql(statement)
            self.assertNotIn("/private", str(raised.exception))
            self.assertNotIn("load_extension", str(raised.exception))
            self.assertIn("bounded SELECT or WITH", str(raised.exception))

    def test_reload_is_atomic_and_old_details_keep_their_snapshot(self):
        self.store = Store(self.root, "http://127.0.0.1:12345")
        self.store.requeue("division", "11")
        self.succeed("division", "11", division(11, 9, "9 - 1"))
        self.store.close()
        self.assertTrue(self.archive.overview()["archive"]["source_changed"])
        old = self.archive.detail("games", "101")
        self.assertEqual(old["item"]["home_score"], 2)
        self.assertEqual(old["record"]["home_score"], 2)
        self.assertTrue(all(row["record"]["home_score"] == 2 for row in old["observations"]))
        with ThreadPoolExecutor(max_workers=4) as executor:
            calls = [executor.submit(self.archive.overview), executor.submit(self.archive.reload),
                     executor.submit(self.archive.list_items, "games", {}),
                     executor.submit(self.archive.sql, "SELECT count(*) FROM games")]
            for call in calls:
                self.assertIsInstance(call.result(), dict)
        self.assertEqual(self.archive.detail("games", "101")["record"]["home_score"], 9)
        self.assertFalse(self.archive.coverage()["report_fresh"])
        self.assertFalse(self.archive.overview()["archive"]["source_changed"])


class GameFilterScaleTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temporary = tempfile.TemporaryDirectory()
        synthetic_archive(Path(cls.temporary.name))
        cls.archive = Archive(Path(cls.temporary.name))
        cls.everything = cls.all_pages({})
        cls.snapshot = cls.archive.list_items("games", {})["snapshot"]

    @classmethod
    def tearDownClass(cls):
        cls.temporary.cleanup()

    @classmethod
    def all_pages(cls, params):
        items, offset = [], 0
        while True:
            page = cls.archive.list_items("games", {**params, "limit": "200", "offset": str(offset)})
            items += page["items"]
            offset += 200
            if offset >= page["total"]:
                return items

    def instrument(self):
        state = self.archive._state
        order, games = CountingOrder(state["order"]["games"]), TouchedItems(state["items"]["games"])
        self.archive._state = {**state, "order": {**state["order"], "games": order},
                               "items": {**state["items"], "games": games}}
        self.addCleanup(setattr, self.archive, "_state", state)
        return order, games

    def expected_from_game_fields(self, params):
        nonindexed = {key: value for key, value in params.items() if key not in ("session", "division", "team", "year")}
        scoped = self.all_pages(nonindexed) if nonindexed else self.everything

        def keeps(item):
            return (all(params[key] in (item["home_" + field], item["away_" + field])
                        for key, field in (("session", "session_id"), ("division", "division_id"), ("team", "id"))
                        if key in params)
                    and ("year" not in params or (item["start_local"] or "")[:4] == params["year"]))
        return [item for item in scoped if keeps(item)]

    def test_full_walk_is_newest_first_with_numeric_ties_and_missing_times_last(self):
        ids = [item["id"] for item in self.everything]
        self.assertEqual(len(ids), SYNTHETIC_GAMES)
        by_start = {item["id"]: item["start_local"] or "" for item in self.everything}
        self.assertEqual(ids, sorted(by_start, key=lambda ident: (by_start[ident], int(ident)), reverse=True))
        self.assertNotEqual(ids, sorted(by_start, key=lambda ident: (by_start[ident], ident), reverse=True))
        self.assertIsNone(self.everything[-1]["start_local"])

    def test_two_matches_and_empty_results_never_walk_the_whole_archive(self):
        order, games = self.instrument()
        result = self.archive.list_items("games", {"team": SPARSE_TEAM})
        self.assertEqual([item["id"] for item in result["items"]], ["1000", "999"])
        self.assertEqual((result["total"], result["limit"], result["offset"]), (2, 50, 0))
        self.assertEqual(result["items"][0]["away_name"], "Opponent")
        self.assertIs(result["items"][1]["scored"], False)
        self.assertEqual(result["items"], [item for item in self.everything if item["id"] in ("1000", "999")])
        self.assertEqual(order.visits, 0)
        self.assertEqual(games.touched, {"1000", "999"})
        for params in ({"team": ABSENT_TEAM, "limit": "7", "offset": "3"}, {"team": SPARSE_TEAM, "year": "2010", "limit": "7", "offset": "3"}):
            with self.subTest(params=params):
                games.touched.clear()
                self.assertEqual(self.archive.list_items("games", params), {
                    "items": [], "total": 0, "limit": 7, "offset": 3, "snapshot": self.snapshot})
                self.assertEqual(order.visits, 0)
                self.assertEqual(games.touched, set())

    def test_broad_filters_keep_the_preordered_walk(self):
        expected = self.expected_from_game_fields({"team": BROAD_TEAM})
        order, _ = self.instrument()
        result = self.archive.list_items("games", {"team": BROAD_TEAM, "limit": "5"})
        self.assertEqual(result, {"items": expected[:5], "total": len(expected), "limit": 5, "offset": 0,
                                  "snapshot": self.snapshot})
        self.assertEqual(order.visits, SYNTHETIC_GAMES)

    def test_head_to_head_matches_an_independent_sqlite_count_across_pages_and_dates(self):
        sql = ("SELECT id,home_id,home_score,away_score FROM games WHERE ((home_id='31' AND away_id='32') "
               "OR (home_id='32' AND away_id='31')) AND (?1 IS NULL OR substr(start_local,1,10) BETWEEN ?1 AND ?2)")
        database = Path(self.temporary.name) / "collector.sqlite3"
        for dates, expected in (((None, None), (1000, 857, 143)), (("2011-03-01", "2011-09-30"), (191, 163, 28))):
            with closing(sqlite3.connect(database)) as db:
                rows = db.execute(sql, dates).fetchall()
            scored = [row for row in rows if row[2] is not None and row[3] is not None]
            counts = (len({row[0] for row in rows}), len(scored), len(rows) - len(scored))
            self.assertEqual(counts, expected)
            params = {key: day for key, day in zip(("from", "to"), dates) if day}
            items = self.all_pages({**params, "team": "31", "opponent": "32"})
            self.assertEqual(len(items), counts[0])
            matched = {row[0] for row in rows}
            self.assertEqual([item["id"] for item in items],
                             [item["id"] for item in self.everything if item["id"] in matched])
            self.assertEqual(self.all_pages({**params, "team": "32", "opponent": "31"}), items)
            for offset in ("0", "50"):
                page = self.archive.list_items("games", {**params, "team": "31", "opponent": "32", "offset": offset})
                summary = page["head_to_head"]
                self.assertEqual((page["total"], summary["scored"], summary["unscored"]), counts)
                self.assertEqual(summary["won"] + summary["lost"] + summary["drew"], counts[1])
                self.assertEqual(summary["goals_for"],
                                 sum(row[2] if row[1] == "31" else row[3] for row in scored))

    def test_indexed_filters_match_the_full_walk_across_pages(self):
        cases = [{"team": SPARSE_TEAM}, {"team": ABSENT_TEAM}, {"team": RECURRING_TEAM}, {"team": RECURRING_TEAM, "year": "2010"},
                 {"team": "5003"}, {"team": BROAD_TEAM}, {"team": "32"}, {"session": "327"}, {"session": "328"},
                 {"division": "13"}, {"division": "12", "team": BROAD_TEAM}, {"year": "2011"},
                 {"team": RECURRING_TEAM, "status": "unscored"}, {"team": RECURRING_TEAM, "from": "2011-03-01", "to": "2011-09-30"},
                 {"team": RECURRING_TEAM, "field": "2"}, {"team": RECURRING_TEAM, "search": "60"}, {"team": BROAD_TEAM, "search": "opponent"},
                 {"session": "328", "year": "2010", "status": "scored"}, {"team": SPARSE_TEAM, "from": "2011-06-15"}]
        for params in cases:
            expected = self.expected_from_game_fields(params)
            if params.get("team") == RECURRING_TEAM:
                self.assertTrue(expected, params)
            for limit, offset in ((1, 0), (1, 1), (7, 3), (200, 0), (50, max(len(expected) - 2, 0)), (5, len(expected))):
                with self.subTest(params=params, limit=limit, offset=offset):
                    page = self.archive.list_items("games", {**params, "limit": str(limit), "offset": str(offset)})
                    self.assertEqual(page, {"items": expected[offset:offset + limit], "total": len(expected),
                                            "limit": limit, "offset": offset, "snapshot": self.snapshot})
        self.assertTrue(any(item["start_local"] is None for item in self.expected_from_game_fields({"team": RECURRING_TEAM})))
        with self.assertRaises(QueryError):
            self.archive.list_items("games", {"team": SPARSE_TEAM, "player": "7"})


if __name__ == "__main__":
    unittest.main()
