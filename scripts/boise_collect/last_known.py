"""The coming games the calendar backend may show while the league is down.

One small JSON object beside the archive. The backend may read this object and
nothing else in the bucket, so it holds only what the page shows: no coaches,
players, leaders, results or evidence.
"""

from datetime import datetime, timezone
import json

from .collector import BOISE
from .hosted_storage import Conflict


KEY = "control/last-known-games.json"


def document(conn, generation, now):
    """Return each division's coming games as the league listed them when that
    division was last checked. A division without any is left out."""
    names = dict(conn.execute("SELECT id,name FROM teams"))
    since = datetime.fromtimestamp(now, BOISE).strftime("%Y-%m-%dT%H:%M:%S")
    divisions = {}
    # Only the newest list counts. The games table also keeps games that the
    # league has since taken off a division's list.
    rows = conn.execute(
        """SELECT d.id,d.name,d.season_number,d.game_minutes,r.last_success_at,o.data_json
           FROM divisions d
           JOIN resources r ON r.kind='division' AND r.key=d.id
           JOIN game_observations o ON o.snapshot_id=r.last_success_snapshot_id
           WHERE json_extract(o.data_json,'$.start_local')>=?
           ORDER BY d.id,json_extract(o.data_json,'$.start_local'),o.game_id""", (since,))
    for ident, name, season, minutes, checked, data in rows:
        game = json.loads(data)
        home, away = names.get(game["home_id"]), names.get(game["away_id"])
        # The live schedule also leaves out a game until all of these are known.
        if not (home and away and game["field"]):
            continue
        division = divisions.setdefault(ident, {
            "id": ident, "name": name, "code": None, "season": season, "game_minutes": minutes,
            "checked_at": datetime.fromtimestamp(checked, timezone.utc).isoformat(timespec="seconds"),
            "teams": [], "games": []})
        division["games"].append({"id": game["id"], "start": game["start_local"], "field": game["field"],
                                  "home_id": game["home_id"], "home": home,
                                  "away_id": game["away_id"], "away": away})
    for ident, division in divisions.items():
        playing = {game[side] for game in division["games"] for side in ("home_id", "away_id")}
        for team, name, code, division_name in conn.execute(
                """SELECT id,name,json_extract(data_json,'$.div_code'),json_extract(data_json,'$.division_name')
                   FROM teams WHERE division_id=? ORDER BY id""", (ident,)):
            if team in playing:
                division["teams"].append({"id": team, "name": name})
                # The league names a division on its Teams, and not always on itself.
                division["name"] = division["name"] or division_name
                division["code"] = division["code"] or code
    return {"version": 1, "generation": generation, "divisions": list(divisions.values())}


def publish(objects, value):
    try:
        objects.write(KEY, value)
    except Conflict:
        current, etag = objects.read(KEY)
        if current != value:
            objects.write(KEY, value, etag)
