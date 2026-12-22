# Local Boise archive explorer

The explorer opens the collected archive in a local browser. It reads SQLite,
verified sanitized evidence and the saved coverage report, makes no LPS requests,
and cannot edit the archive.
Its address defaults to `http://127.0.0.1:8767/`.

## Open the installed tool

From a terminal:

```sh
"$HOME/Library/Application Support/LPS Boise Collector/bin/lps-boise-explorer"
```

Open the printed address in a browser. Keep that terminal running; Ctrl-C stops
the server. `--port 8768` selects another port if the default is occupied. The
server always binds to loopback. It does not install a scheduler or open access
to other computers.

The launcher uses the installed Python interpreter and defaults to
`~/Library/Application Support/LPS Boise Collector/data/boise-history`. Pass
`--data-dir /absolute/path` to inspect another compatible collector archive.

## Browse and query

- **Sessions:** choose an observed game year or search for a session number/ID,
  then open its divisions, teams, or games. Dates come from observed games, not
  unreliable estimated season dates. Source season dates and catalog status are
  shown separately, with warnings for suspect dates.
- **Teams:** search a name or registration ID, optionally within a session or
  division. A team detail shows supplied official standings, its schedule and
  leaderboard entries, color, dropped status and division code. Same-name
  registrations are listed separately.
- **Players:** search by source player ID or filter supplied leaderboard entries
  by team, session or division. Names were not retained. Filtered totals include
  only matching entries; a player detail shows all supplied entries for that ID.
  These totals are not complete career statistics or match appearances.
- **Games:** search a game ID or team name, and filter by session, division, team,
  field, date range and scored/unscored state. Home/away links open each registration.
  Game details distinguish the latest timing from consistent earlier observations.
  Source observations and the unchanged latest record remain available.
- **Head to head:** in Games, enter two different registration IDs as **Team ID**
  and **Opponent ID**, or choose **Compare these teams head to head** on a game.
  Only games between those two registrations match, in either home/away order.
  The other filters still apply. The summary covers every matching game, not just
  the displayed page. Wins, losses, draws and goals come from complete reported
  scores, seen from the Team ID's side; **Swap sides** reverses them. Unscored
  games are counted separately, and no forfeit is inferred. Registrations that
  share a name stay separate. These totals are not official standings, and an
  empty result does not establish that the two never met.
- **Query:** run one bounded read-only SQLite query, use a supplied example, or
  inspect the schema. Results are limited to 500 rows, one MiB overall and 64 KiB
  per cell, with a two-second execution budget. Writes, schema changes, external
  attachments, extension loading and file functions are rejected.
- **Coverage:** inspect the saved yearly coverage, unresolved request records,
  evidence status, catalog freshness, named-refresh progress and data limitations.

**Export displayed rows** downloads the table page or query result as CSV. In
Games, **Export all N matching games** downloads every game that matches the
applied filters, in list order, from any page. It reads 200 games at a time from
the loaded snapshot, shows its progress and saves the file only once every game
has arrived. **Cancel**, leaving the list, reloading the archive or a failed
request stops it without a file.

Text cells that could be interpreted as spreadsheet formulas are escaped. Export
does not change the database. Metadata, warning text and timing/source
provenance are included where supplied.

## Calendar examples

Start `task explorer:run` against the archive you want to check. Open **Query**,
choose an example under **Start with a query**, then select **Run query**.
Compare the results with [the dated counts](../../README.md#what-the-archive-shows)
only if you have the same generation. Each run reads the current SQLite file.

- **Calendar moves by game ID** compares known kickoff times and fields for
  each repeated ID. `moved_same_sides` counts changed games that kept the same
  home and away registrations.
- **Missing listings and cancellation signals** compares each successful division
  list with the next one, including an empty list. A game can reappear or still
  be listed elsewhere. The nonnumeric result and cleared field counts cover all
  observations. Neither establishes why a listing changed.
- **Game lengths and field gaps by Session** ranks the four highest Session
  numbers, newest first, including divisions without fixtures. The query uses
  each game's last recorded start and its home Team's division. For known lengths
  other than 45 minutes, it measures minutes to the next kickoff on the same
  field, both within that division and across all divisions. Rows group divisions
  with the same length and minimum gaps. A dash means no comparison.
- **Pending games and lead times** divides games pending at first sight by all
  observed games. A timed game counts as pending if its field, a side ID or
  that side's metadata is missing. The collector requires both IDs and records
  missing team objects as warnings. It does not store names per observation.
  Lead hours run from the first pending sighting to the kickoff in that snapshot.
  The median and nearest-rank 90th percentile use only sightings before kickoff.
  Separate counts cover missing UTC times and sightings at or after kickoff.
  These intervals cannot tell when the missing details filled in.

## Interpret the results

Session and division game filters include either participant, so crossovers remain
visible. Games are deduplicated by source game ID. Five games in this archive cross
session numbers and therefore appear under both relevant sessions, while the
global total counts each once.

The two unavailable division details retain known teams and games supplied by
other records. They remain visibly unavailable; absence of a standing or leaderboard
is not a zero total. Published standings remain separate from score-derived audits.
All displayed kickoff times use the archive's Mountain wall-time convention.

Division details include classification, expected games, match length and scoring
rules. Expand **More source metadata** for supplied fees, publication flags and
source dates. Fees remain raw source values without an assumed currency.
**Where this metadata came from** identifies each field's source snapshot and
fetch time. Catalog-only records have no validated detailed response yet; empty
standings or missing dated games must not be interpreted as zero activity.

Earlier slot timing is exposed only when observations agree on one end time for
the same kickoff, participants and field. Conflicting observations leave the
available end unknown. The browse view does not rewrite the database. Damaged or
missing evidence is excluded from evidence-derived metadata and reported in
Coverage. Raw source dates are never corrected by adding a century.

Browse views use a coherent in-memory snapshot. **Reload archive** refreshes that
snapshot without collecting data. SQL queries use a fresh read-only connection.
After a new collection, reload the explorer to align browsing with the updated
database. Coverage checks the last successful snapshot for each source on reload.
Expand **Failed verification** or **Unchecked by the explorer** to see the snapshot
ID, source and reason. Files above the explorer's 16 MiB limit appear as unchecked.
Independently stored records remain available.

The archive-wide verdict alongside those totals comes from the dated, saved
coverage report. Coverage labels a stale verdict **Historical result** and
distinguishes a missing report from an unreadable one. To check all historical
snapshots again, explicitly regenerate the report with the collector.

## Develop and install

```sh
task explorer:run
task explorer:test
task collector:test
```

`explorer:run` accepts `LPS_DATA_DIR` and extra arguments, for example
`task explorer:run -- --port 8768`. The tests use temporary synthetic archives,
not live collection. The Python suite runs with `task collector:test`.
`task explorer:test` also runs `task explorer:check`, which needs Node.js
to check the JavaScript syntax.

After committing verified changes, `task collector:install` installs both the
collector and explorer launchers. It validates their help entry points before
activating a release, preserves existing data and rejects unmanaged launcher
files. No global shell configuration or cloud publication is required.

The explorer enforces read-only database connections, bounded query execution,
loopback Host/Origin checks and a same-origin content policy. It serves only its
explicit application assets and API routes. Request contents are not logged.
