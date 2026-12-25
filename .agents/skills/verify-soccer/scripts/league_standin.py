#!/usr/bin/env python3
"""A stand-in for the league's schedule service, for the verify-soccer skill.

It answers the three reads the backend makes (internal/league), in the shape
the client's own tests hold, with the invented Teams of league_seed.json:

    GET /teams/search_teams?name=...&facility_id=...   the Team list
    GET /teams/{id}                                     one Team and its games
    GET /division_seasons/{id}                          one division's facts

Any other path answers the league's 404 for an unknown route. Every league
request is written to the log, one JSON line each, before it is answered.
Paths under /__standin/ change what the stand-in answers. They are not league
routes and are not logged.

It also stands in for S3 and the one archive file the backend may read there,
the games the archive worker last saw. The file is missing until
`verify league archive DAYS` says how many days ago it was checked.

`verify launch` starts it. Started by hand, it serves on a free loopback port
until it is stopped, and writes that port to the port file. Keep its three
files outside the checkout; SKILL.md has the whole command line:

    league_standin.py --run-id demo --seed league_seed.json --log DIR/league.log \
        --resolved DIR/seed.json --port-file DIR/port.txt

Standard library only.
"""

import argparse
import json
import os
import re
import sys
import threading
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit
from zoneinfo import ZoneInfo

MOUNTAIN = "America/Denver"
CONTROL = "/__standin/"
ARCHIVE = "/soccer-archive-verify/control/last-known-games.json"
UNKNOWN_ROUTE = {"status": 404, "error": "Not Found"}


def name_matches(pattern, name):
    """The league's team search: a prefix match that ignores case, where % is
    any run of characters and _ is any one."""
    parts = []
    for char in pattern:
        if char == "%":
            parts.append(".*")
        elif char == "_":
            parts.append(".")
        else:
            parts.append(re.escape(char))
    return re.match("".join(parts), name.strip(), re.IGNORECASE | re.DOTALL) is not None


class League:
    """The seeded league, the day it starts on, and what it is told to do."""

    def __init__(self, seed, run_id, log_path):
        self.seed = seed
        self.run_id = run_id
        self.zone = ZoneInfo(MOUNTAIN)
        self.anchor = datetime.now(self.zone).date()
        self.facility = seed["facility_id"]
        self.divisions = {d["id"]: d for d in seed["divisions"]}
        self.teams = {t["id"]: t for t in seed["teams"]}
        for team in seed["teams"]:
            if team["division"] not in self.divisions:
                raise ValueError(
                    "team %s names division %s, which is not in the seed" % (team["id"], team["division"])
                )
        for game in seed["games"]:
            for side in ("home", "away"):
                if game[side] not in self.teams:
                    raise ValueError(
                        "game %s names team %s, which is not in the seed" % (game["id"], game[side])
                    )
        self.withheld = {str(g["id"]) for g in seed["games"] if g.get("withheld")}
        self.lock = threading.Lock()
        self.overrides = {}
        self.posted = set()
        self.archive_days = None
        self.requests = 0
        self.log = open(log_path, "a", encoding="utf-8")

    def start_of(self, game):
        """A game's start in Mountain time, or None when it is not scheduled."""
        if game.get("day") is None or not game.get("time"):
            return None
        hour, minute = (int(part) for part in game["time"].split(":"))
        day = self.anchor + timedelta(days=game["day"])
        return datetime(day.year, day.month, day.day, hour, minute, tzinfo=self.zone)

    def facility_of(self, team):
        return team.get("facility", self.facility)

    def facility_name(self, facility):
        return "Boise" if facility == self.facility else "Another Facility"

    def list_row(self, team):
        division = self.divisions[team["division"]]
        facility = self.facility_of(team)
        return {
            "UTeamID": team["id"],
            "team_name": team["name"],
            "division_name": division["name"],
            "div_code": division["code"],
            "Dropped": bool(team.get("dropped")),
            "UCoachID": team["coach"],
            "UAltID": None,
            "UDivSeasonID": division["id"],
            "Season": division["season"],
            "role_result": None,
            "facility_name": self.facility_name(facility),
            "team_action": None,
            "player_that_belongs": None,
            "FacilityID": facility,
            "Color": None,
        }

    def game_row(self, game):
        start = self.start_of(game)
        # The league labels Boise's local times as UTC.
        when = start.strftime("%Y-%m-%dT%H:%M:%S.000Z") if start else ""
        field = game["field"]
        if isinstance(field, int):
            field_name, number = "Field %d" % field, field
        else:
            field_name, number = str(field), 0
        home, away = self.teams[game["home"]], self.teams[game["away"]]
        return {
            "UGameID": game["id"],
            "SchedGameDateTime": when,
            "schedGameEndTime": None,
            "field_name": field_name,
            "Field": number,
            "result": game.get("result"),
            "FacilityID": self.facility,
            "UTeam1": home["id"],
            "UTeam2": away["id"],
            "home_team": {"UTeamID": home["id"], "team_name": home["name"]},
            "visitor_team": {"UTeamID": away["id"], "team_name": away["name"]},
        }

    def team_answer(self, team, posted):
        division = self.divisions[team["division"]]
        facility = self.facility_of(team)
        games = []
        for game in self.seed["games"]:
            if team["id"] not in (game["home"], game["away"]):
                continue
            if game.get("withheld") and str(game["id"]) not in posted:
                continue
            games.append(self.game_row(game))
        return {
            "team": {
                "UTeamID": team["id"],
                "team_name": team["name"],
                "division_name": division["name"],
                "div_code": division["code"],
                "Dropped": bool(team.get("dropped")),
                "UCoachID": team["coach"],
                "UDivSeasonID": division["id"],
                "Season": division["season"],
                "facility_name": self.facility_name(facility),
                "FacilityID": facility,
            },
            "games": games,
            "standings": [
                {
                    "Season": division["season"],
                    "TeamName": team["name"],
                    "UTeamID": team["id"],
                    "UDivSeasonID": division["id"],
                    "position": 1,
                }
            ],
            "roster": None,
        }

    def division_answer(self, division):
        # The league stores the estimated dates 100 years early.
        return {
            "games": [],
            "player_standings": [],
            "teams": [],
            "division_name": division["name"],
            "division_season": {
                "DivSeasonID": None,
                "DivisionID": division["id"] - 90000,
                "Season": division["season"],
                "GameLength": division["game_length"],
                "FacilityID": division.get("facility", self.facility),
                "UDivSeasonID": division["id"],
                "NumGames": division["num_games"],
                "LastGameDate": None,
                "FirstGameDate": None,
                "est_start_date": division["est_start"] + "T00:00:00.000Z",
                "est_end_date": division["est_end"] + "T00:00:00.000Z",
                "season_id": 6000 + division["season"],
            },
            "win_point": 3,
            "tie_point": 1,
            "loss_point": 0,
            "goal_point": 0,
        }

    def answer(self, method, path, query):
        """The status and body for one league request."""
        if method != "GET":
            return 404, UNKNOWN_ROUTE
        with self.lock:
            action = self.overrides.get(path)
            posted = set(self.posted)
        if action == "throttle":
            return 429, {"message": "too many requests"}
        if action == "fail":
            return 503, {"message": "the stand-in is told to fail this path"}
        if path == "/teams/search_teams":
            name = (query.get("name") or [""])[0]
            # Not filtered by facility_id: the one Team at another Facility is
            # in every list, so the backend's own filter is what leaves it out.
            # The league does not list the Teams of a Session that has ended.
            return 200, [
                self.list_row(t) for t in self.seed["teams"]
                if not self.divisions[t["division"]].get("ended") and name_matches(name, t["name"])
            ]
        match = re.fullmatch(r"/teams/([0-9]+)", path)
        if match:
            team = self.teams.get(int(match.group(1)))
            if team is None or action == "forget":
                return 404, {"message": "team not found"}
            return 200, self.team_answer(team, posted)
        match = re.fullmatch(r"/division_seasons/([0-9]+)", path)
        if match:
            division = self.divisions.get(int(match.group(1)))
            if division is None or action == "forget":
                return 404, {"message": "Division Season not found"}
            return 200, self.division_answer(division)
        return 404, UNKNOWN_ROUTE

    def archive_answer(self):
        """S3's answer for the archive worker's file (scripts/boise_collect/last_known.py)."""
        with self.lock:
            days = self.archive_days
        if days is None:
            return 403, {"error": "AccessDenied"}
        checked = datetime.now(timezone.utc) - timedelta(days=days)
        divisions = []
        for division in self.seed["divisions"]:
            games = []
            for game in self.seed["games"]:
                start = self.start_of(game)
                home, away = self.teams[game["home"]], self.teams[game["away"]]
                if game.get("withheld") or start is None or start < checked:
                    continue
                if division["id"] not in (home["division"], away["division"]):
                    continue
                games.append({
                    "id": str(game["id"]), "start": start.strftime("%Y-%m-%dT%H:%M:%S"), "field": str(game["field"]),
                    "home_id": str(home["id"]), "home": home["name"],
                    "away_id": str(away["id"]), "away": away["name"],
                })
            playing = {game[side] for game in games for side in ("home_id", "away_id")}
            if games:
                divisions.append({
                    "id": str(division["id"]), "name": division["name"], "code": division["code"],
                    "season": division["season"], "game_minutes": division["game_length"],
                    "checked_at": checked.isoformat(timespec="seconds"),
                    "teams": [
                        {"id": str(t["id"]), "name": t["name"]} for t in self.seed["teams"]
                        if t["division"] == division["id"] and str(t["id"]) in playing
                    ],
                    "games": games,
                })
        return 200, {"version": 1, "generation": "0" * 64, "divisions": divisions}

    def record(self, method, path, query, status, headers):
        line = {
            "time": datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z"),
            "method": method,
            "path": path,
            "query": query,
            "status": status,
            "credentials": bool(headers.get("Cookie") or headers.get("Authorization")),
        }
        with self.lock:
            self.requests += 1
            self.log.write(json.dumps(line, separators=(",", ":")) + "\n")
            self.log.flush()

    def state(self):
        def paths(action):
            return sorted(path for path, rule in self.overrides.items() if rule == action)

        return {
            "run_id": self.run_id,
            "pid": os.getpid(),
            "anchor": self.anchor.isoformat(),
            "failing": paths("fail"),
            "forgotten": paths("forget"),
            "throttled": paths("throttle"),
            "posted": sorted(self.posted),
            "archive": [] if self.archive_days is None else ["%d days ago" % self.archive_days],
            "requests": self.requests,
        }

    def control(self, method, path, query):
        """Change what the league answers. Returns a status and the new state."""
        action = path[len(CONTROL) :]

        def one(key):
            return (query.get(key) or [""])[0]

        with self.lock:
            if action == "state":
                return 200, self.state()
            if method != "POST":
                return 405, {"error": "this control takes POST"}
            if action in ("fail", "forget", "throttle"):
                target = one("path")
                if not target.startswith("/"):
                    return 400, {"error": "path must start with /"}
                self.overrides[target] = action
            elif action in ("heal", "reset"):
                self.overrides.clear()
                if action == "reset":
                    self.posted.clear()
                    self.archive_days = None
            elif action == "archive":
                if not re.fullmatch(r"[0-9]{1,3}", one("days")):
                    return 400, {"error": "days must be a whole number"}
                self.archive_days = int(one("days"))
            elif action == "post":
                game = one("game")
                if game not in self.withheld:
                    return 400, {
                        "error": "no withheld game %r in the seed; withheld: %s"
                        % (game, sorted(self.withheld))
                    }
                self.posted.add(game)
            else:
                return 404, {"error": "no such control"}
            return 200, self.state()

    def resolved(self):
        """The seed with real dates, and the named values recipes refer to."""
        values = {"anchor": self.anchor.isoformat()}
        games = []
        for game in self.seed["games"]:
            start = self.start_of(game)
            entry = {
                "id": str(game["id"]),
                "home": str(game["home"]),
                "away": str(game["away"]),
                "field": game["field"],
                "withheld": bool(game.get("withheld")),
                "day": game.get("day"),
                "start": None,
            }
            if start is not None:
                division = self.divisions[self.teams[game["home"]]["division"]]
                end = start + timedelta(minutes=division["game_length"])
                next_day = start.date() + timedelta(days=1)
                key = "g%s" % game["id"]
                values[key + "_start"] = start.strftime("%Y%m%dT%H%M%S")
                values[key + "_end"] = end.strftime("%Y%m%dT%H%M%S")
                values[key + "_date"] = start.strftime("%Y%m%d")
                values[key + "_next_date"] = next_day.strftime("%Y%m%d")
                values[key + "_start_rfc3339"] = start.isoformat()
                values[key + "_end_rfc3339"] = end.isoformat()
                entry["start"] = start.isoformat()
            games.append(entry)
        teams = []
        for team in self.seed["teams"]:
            division = self.divisions[team["division"]]
            teams.append(
                {
                    "id": str(team["id"]),
                    "name": team["name"],
                    "division": str(division["id"]),
                    "season": str(division["season"]),
                    "coach": str(team["coach"]),
                    "dropped": bool(team.get("dropped")),
                    "facility": str(self.facility_of(team)),
                }
            )
        return {
            "run_id": self.run_id,
            "anchor": self.anchor.isoformat(),
            "timezone": MOUNTAIN,
            "probe_team": str(self.seed["probe_team"]),
            "values": values,
            "teams": teams,
            "games": games,
        }


class Handler(BaseHTTPRequestHandler):
    league = None
    server_version = "league-standin"

    def log_message(self, format, *args):
        return  # the league log is the record; nothing goes to stderr per request

    def serve(self):
        parts = urlsplit(self.path)
        query = parse_qs(parts.query, keep_blank_values=True)
        length = int(self.headers.get("Content-Length") or 0)
        if length:
            self.rfile.read(length)
        if parts.path.startswith(CONTROL):
            status, body = self.league.control(self.command, parts.path, query)
        elif parts.path == ARCHIVE:
            status, body = self.league.archive_answer()
        else:
            status, body = self.league.answer(self.command, parts.path, query)
            self.league.record(self.command, parts.path, parts.query, status, self.headers)
        data = json.dumps(body).encode("utf-8")
        self.send_response(status)
        if status == 429:
            self.send_header("Retry-After", "120")
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(data)

    do_GET = do_HEAD = do_POST = do_PUT = do_PATCH = do_DELETE = serve


def main():
    parser = argparse.ArgumentParser(
        description="Stand-in for the league's schedule service (verify-soccer)."
    )
    parser.add_argument("--run-id", required=True, help="the run this stand-in belongs to")
    parser.add_argument("--seed", required=True, help="league_seed.json")
    parser.add_argument("--log", required=True, help="file that gets one JSON line per league request")
    parser.add_argument("--resolved", required=True, help="file that gets the seed with this run's dates")
    parser.add_argument("--port-file", required=True, help="file that gets the port once it is bound")
    parser.add_argument("--port", type=int, default=0, help="loopback port; default: a free one")
    args = parser.parse_args()

    seed = json.loads(Path(args.seed).read_text(encoding="utf-8"))
    league = League(seed, args.run_id, args.log)
    Path(args.resolved).write_text(json.dumps(league.resolved(), indent=2) + "\n", encoding="utf-8")

    Handler.league = league
    server = ThreadingHTTPServer(("127.0.0.1", args.port), Handler)
    server.daemon_threads = True
    pending = Path(args.port_file + ".tmp")
    pending.write_text(str(server.server_address[1]), encoding="utf-8")
    os.replace(pending, args.port_file)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    return 0


if __name__ == "__main__":
    sys.exit(main())
