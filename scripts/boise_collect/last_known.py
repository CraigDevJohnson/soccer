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
    """Return the coming games of each division as the league listed them when
    that division was last checked, and the Teams of each that play in any of
    them. A Team's own division is here even with no coming game on its list,
    because its check decides how long the Team's games may be shown."""
    names = dict(conn.execute("SELECT id,name FROM teams"))
    since = datetime.fromtimestamp(now, BOISE).strftime("%Y-%m-%dT%H:%M:%S")
    games, playing = {}, set()
    # Only the newest list counts. The games table also keeps games that the
    # league has since taken off a division's list. A game between divisions is
    # on both lists, so it also goes when the other Team's division dropped it
    # more recently. A division that its Teams have left says nothing about it.
    rows = conn.execute(
        """SELECT r.key,o.data_json
           FROM resources r JOIN game_observations o ON o.snapshot_id=r.last_success_snapshot_id
           WHERE r.kind='division' AND json_extract(o.data_json,'$.start_local')>=?
             AND NOT EXISTS (
               SELECT 1 FROM game_observations past
               JOIN snapshots s ON s.id=past.snapshot_id AND s.kind='division'
               JOIN resources other ON other.kind='division' AND other.key=s.key
               WHERE past.game_id=o.game_id AND other.last_success_at>r.last_success_at
                 AND s.key IN (SELECT division_id FROM teams WHERE id IN (
                   json_extract(o.data_json,'$.home_id'),json_extract(o.data_json,'$.away_id')))
                 AND NOT EXISTS (SELECT 1 FROM game_observations newest
                                 WHERE newest.snapshot_id=other.last_success_snapshot_id
                                   AND newest.game_id=o.game_id))
           ORDER BY json_extract(o.data_json,'$.start_local'),o.game_id""", (since,))
    for ident, data in rows:
        game = json.loads(data)
        home, away = names.get(game["home_id"]), names.get(game["away_id"])
        # The live schedule also leaves out a game until all of these are known.
        if not (home and away and game["field"]):
            continue
        playing |= {game["home_id"], game["away_id"]}
        games.setdefault(ident, []).append({
            "id": game["id"], "start": game["start_local"], "field": game["field"],
            "home_id": game["home_id"], "home": home, "away_id": game["away_id"], "away": away})
    teams = {}
    for team, name, ident, code, division_name in conn.execute(
            """SELECT id,name,division_id,json_extract(data_json,'$.div_code'),json_extract(data_json,'$.division_name')
               FROM teams WHERE division_id IS NOT NULL ORDER BY id"""):
        if team in playing:
            teams.setdefault(ident, []).append((team, name, code, division_name))
    divisions = []
    for ident in sorted(games.keys() | teams.keys()):
        name, season, minutes, checked = conn.execute(
            """SELECT d.name,d.season_number,d.game_minutes,r.last_success_at
               FROM (SELECT ? AS id) wanted LEFT JOIN divisions d ON d.id=wanted.id
               LEFT JOIN resources r ON r.kind='division' AND r.key=wanted.id""", (ident,)).fetchone()
        own = teams.get(ident, [])
        divisions.append({
            "id": ident,
            # The league names a division on its Teams, and not always on itself.
            "name": name or next((t[3] for t in own if t[3]), None),
            "code": next((t[2] for t in own if t[2]), None),
            "season": season, "game_minutes": minutes,
            # Null when the league never answered for this division.
            "checked_at": checked and datetime.fromtimestamp(checked, timezone.utc).isoformat(timespec="seconds"),
            "teams": [{"id": t[0], "name": t[1]} for t in own], "games": games.get(ident, [])})
    return {"version": 1, "generation": generation, "divisions": divisions}


def publish(objects, value):
    try:
        objects.write(KEY, value)
    except Conflict:
        current, etag = objects.read(KEY)
        if current != value:
            objects.write(KEY, value, etag)
