# soccer

[![CI](https://github.com/CraigDevJohnson/soccer/actions/workflows/ci.yml/badge.svg)](https://github.com/CraigDevJohnson/soccer/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

**Let's Plan Soccer.** Link. Plan. Score

The Let's Plan Soccer backend: it puts a Let's Play Soccer Team's games into a calendar. It is unofficial and not affiliated with Let's Play Soccer.

This is one Tool behind [The Lobby](https://github.com/CraigDevJohnson/the-lobby), which owns every screen and sign-in (ADR 0001 there). The site calls this backend with signed requests to its Lambda address (ADR 0006). The only other thing that starts it is its own schedule, for the [league check](#the-league-check). It is a Go/Chi server that runs on AWS Lambda through an adapter and as an ordinary server on a developer's computer (ADR 0002). The league client and the .ics writer come from the archived [soccer_scraper](https://github.com/CraigDevJohnson/soccer_scraper). Left behind on purpose: its email change alerts and DynamoDB, and its "Special Event" title for one Team; every game gets the title described under The Visitor flow instead. The league's schedule service is undocumented. The client reads the shape seen live on 2026-10-10 (`GET /teams/{id}`: a `team` object with its division, `games` with `UGameID`, the division `standings`), still accepts soccer_scraper's older `game_id`, accepts numbers or strings where the league might change its mind, and treats any answer it cannot read as the league being unavailable, never as a Team being gone. Only a 404 or 410 whose body is the league's own `{"message":"team not found"}`, or a `team` with no name, means a wrong Team ID; any other 404, such as an unknown route's, is the league being unavailable. A Team the league places at another Facility than Boise reads as not found; one with no `FacilityID` is accepted. A Team ID belongs to one season; the same people get a new one when they sign up again.

## The Visitor flow

Boise only. A person finds a Team by Team ID, by name search, or by browsing the divisions at the Facility; combines several Teams; keeps the remaining games ticked (the default) or changes them; and gets either a file to download or a Session link that calendar apps fetch. Game times use Mountain time. The title puts the person's Team first, then its opponent and the field, as in `ROVERS vs KICKERS - Field 3`. The Team's side is read from the Team IDs the league puts on each game, or from its name when the league leaves those out; a game between two of the chosen Teams keeps the league's Home vs Away order. The field is the number the league gives (a field the league names instead is written as given). Schedules and calendars leave out a game until the league lists its kickoff, field and both Teams. The description repeats the field and lists the game as the league does, Home vs Away.

Schedules, downloads, Session links, Member links and Google events use the game length the league lists for the Team's division. A game starting at 09:00 in a 35-minute division ends at 09:35. If a game appears on two selected Teams' schedules, the home Team's division sets the length when the sides can be identified. If the length is missing or the lookup fails or times out, that division's games use 45 minutes.

The backend caches division facts for six hours. Each schedule looks up a division at most once. Up to four lookups run at a time and share a three-second budget. Lookups stop at least two seconds before the request deadline. A Session or Member link uses those same facts to check for end-of-Session notices.

After kickoff, a score from the league replaces `vs` in the title. If ROVERS lost away, the title reads `ROVERS 3-5 BANDITS - Field 1`. The description ends with `Final: BANDITS 5, ROVERS 3`, always Home first. A result in words adds only a last line such as `Result: Forfeit`. Upcoming games and games without a result stay unchanged.

Downloads, Session links, Member links and Google event bodies use the same wording. The score comes from the existing Team lookup. A correction appears on the next fetch with the same event ID, start and field.

| Method and path | What it does |
|---|---|
| `GET /teams/{teamID}` | One Team and its games. Each game has a `remaining` flag, the side IDs (`home_id`, `away_id`) when available and an optional `result` for played games |
| `GET /teams/{teamID}?last_known=true` | The same, or while the league is down the games the archive last saw, marked `last_known` (see [Last known games](#last-known-games)) |
| `GET /teams/{teamID}/next` | The Team that carries this one on into the next Session, or the Teams to choose from |
| `GET /schedule?team=…&team=…` | Several Teams combined (up to 10); a game between two of them appears once. Teams that can't be read are listed in `failed` |
| `GET /teams?q=…` | Name search at the Facility (a Team ID matches too) |
| `GET /divisions` | Divisions at the Facility |
| `GET /divisions/{divisionID}/teams` | Teams in one division |
| `POST /calendar` | The chosen games as an .ics download (up to 20 Teams) |
| `POST /links` | A Session link for the chosen games (up to 10 Teams): `{token, url, teams, failed}` |
| `GET /links/{token}` (or `{token}.ics`) | What a calendar app fetches: the chosen games, read afresh from the league, and a notice once a Team's Session is over. `HEAD` works too |
| `POST /feeds` | The calendar behind a Member link and up to 10 Remembered teams after the next Session check (`calendar`, `teams`). With `"google_events": true`, it also returns Google Calendar event bodies (see [Member links](#member-links)) |
| `POST /events` | The chosen games as Google Calendar event bodies (up to 20 Teams), for the site to write into a Member's Google calendar: `{events}` (see Google Calendar events) |
| `GET /league` | Whether the league's schedule service is answering: `{answering}` (see [Is the league answering?](#is-the-league-answering)) |
| `GET /healthz` | 204 |

Only `GET /teams/{teamID}` includes a game's `result`. For the ROVERS game above, it returns `{"for":3,"against":5,"outcome":"lost"}`. The two integers count goals by the requested Team and its opponent. The outcome is `won`, `lost` or `drew`. The field is absent if the game is still `remaining`, the league gives no numeric score or the Team's side is unclear. `GET /schedule` omits it even for one Team.

`POST /calendar` and `POST /links` take the Teams and only what the person changed from the default:

```json
{"team_ids": ["123456", "654321"], "excluded": ["<game id unticked>"], "included": ["<played game id ticked>"], "since": "<as_of from the schedule>"}
```

`since` is the `as_of` of the schedule the person ticked from, so a game that starts while the page is open stays ticked; without it the default is judged from the moment of the request.

A person picks at most ten Teams, so `GET /schedule` and a Session link take ten different Team IDs, and a link is checked when it is made and each time it is read. The backend accepts up to 20 Team IDs on `POST /calendar` and `POST /events`. The site limits a download or an Add to ten Teams. Daily updates and [Member links](#member-links) use `POST /feeds` for up to ten Remembered teams, each with one or two Team IDs. Above a limit the answer is `invalid_team_id`, or `invalid_link` for a link that is read, and the league is not asked.

A Session link's token carries that choice and the moment it was made, so nothing about a Visitor is stored. Games starting after that moment are in unless excluded, so games the league posts later join the link by themselves.

Errors are JSON `{code, message}`: `invalid_team_id` (400), `team_not_found` (404), `invalid_link` (404), `too_large` (413), `not_found` and `method_not_allowed` for unknown routes, `league_unavailable` (503) and `internal` (500). A metric counts the `league_unavailable` log lines, and an alarm counts the `ERROR` lines the backend writes when it returns 500. The league alarm watches the [league check](#the-league-check) instead of people's requests.
For a Team with game rows, the backend reports `league_unavailable` if any one of `SchedGameDateTime`, `home_team.team_name` or `visitor_team.team_name` is missing from every row. An empty string or `null` counts as present and leaves that game unscheduled. An empty `games` list is valid.

When the league fails for any one Team, a download, a new Session link and a Session link fetch all answer 503 rather than leaving that Team out: a file would look complete, a link would lose the Team for good, and a calendar app keeps its last full copy on a 503 but would delete the missing Team's games on a 200.

When the league sends a 429 or 503 with `Retry-After`, the backend pauses new requests to the league for the specified number of seconds or until the given HTTP date. Each running instance keeps its own deadline, capped at ten minutes from the response. A later response can extend the pause. The backend ignores missing or invalid values, zero and dates in the past.

During the pause, calendar requests that need the league return 503 `league_unavailable` immediately. The Directory can still serve its last Team list. The first lookup that needs the league at or after the deadline asks again. The backend logs `league_retry_after` with the status and UTC deadline once when the pause starts or extends. Each affected 503 still writes a `league_unavailable` line.

## The league check

The backend checks the league itself, so an outage shows when no one is asking. On Lambda, a schedule sends the event `{"task":"league-check"}` every 15 minutes. One check makes at most two requests, through the same client a calendar uses:

1. `GET /teams/search_teams?name=B&facility_id=4`, the Teams whose name starts with B. The letter is fixed. One letter lists fewer Teams than the wildcard, which lists them all.
2. `GET /teams/{id}` for the first Team in that list, with its games.

The check passes when the code can read both answers. If the league lists no Team under B, the list alone passes. If it lists rows and none has an ID and a name, the check fails. A check ends within eight seconds and honors a `Retry-After` pause, so a check during a pause fails without asking.

Each check writes one line, `league_check`, with `result` set to `ok` or `failed`, the time it took in `ms`, and the reason in `err` when it failed. A failed check writes no `league_unavailable` line, because those count the requests that people lost. It is not a Lambda error either. The league alarm is green only while a check has succeeded recently ([docs/operations/deploy.md](docs/operations/deploy.md#when-an-alarm-fires)).

`soccer league-check` runs one check on a computer and exits 0 when it passes and 1 when it fails. It asks the real league unless `LEAGUE_BASE_URL` says otherwise.

## Is the league answering?

`GET /league` answers `{"answering": true}` or `{"answering": false}`, so the site can warn before anyone looks a Team up. It reports what the running instance last heard from the league, from a Team or Team list someone asked for or from the scheduled check. "No such Team" counts as an answer.

An answer counts for 20 minutes, longer than the 15 between checks. A failure counts for one minute. After that, the next `GET /league` runs one check itself, at most two requests to the league, and requests that arrive meanwhile share it. So each instance asks for this at most once a minute while the league fails, and not at all while the schedule reaches it. During a `Retry-After` pause it answers `false` without asking.

An outage is this route's answer and not a request someone lost. So it writes neither a `league_unavailable` nor a `league_check` line, and the league alarm does not see it.

## Last known games

While the league is down, `GET /teams/{teamID}?last_known=true` can answer with the coming games the [Boise archive](#boise-historical-archive) saw when it last checked the Team's division. That answer has the usual shape plus `"last_known": {"checked_at": "..."}`, which the page must show. Without `last_known` in the answer, the games came from the league. Craig decided this on 2026-12-24 ([the-lobby#342](https://github.com/CraigDevJohnson/the-lobby/issues/342)).

- **The league comes first.** The backend asks the league every time and answers from the archive's file only when the league fails. Such a request waits the same six seconds for the league as any other. After 4.5 seconds it also starts reading the file, so that the games are ready if the league never answers. The league still failed the request, so it writes its `league_unavailable` line.
- **Seven days.** Games are offered for at most seven days after the archive last checked the Team's division. The league can also list a Team's game in another division; `checked_at` is then the older of the two checks. After seven days, for a Team with no coming games in the file, or when the file cannot be read, the answer is the usual 503. It never says that a Team has no games. An unreadable file also logs `last_known_unavailable`.
- **Never in a calendar.** The archive's copy can miss games the league posted later, and a calendar app would delete those. No other route takes `last_known`: a download, a Session link, a Member link and Google events still answer 503.

The archive worker writes the file, `control/last-known-games.json`, after each verified refresh. It holds the coming games, the Teams that play in them and when each Team's own division was last checked, and no coaches, players or results. When two divisions list a game, only the list checked last counts: it can have moved the game or taken it off. `LAST_KNOWN_BUCKET` names the bucket. Dev collects nothing, so dev has no file and always answers 503.

## Name search and division browsing

The league lists every Team at Boise in the current Session and the next at `GET /teams/search_teams?name=%25&facility_id=4`, with no league account: the name is a prefix match and `%` is its wildcard, so the one request lists them all. Ended Sessions are not listed, so a search or a division finds the Teams of this Session and the next, and each Team and division carries its Session (`season`). The Directory keeps that list in memory for an hour and searches it there: a name matches on any part of it, ignoring case, a Team ID matches whole, and a search answers at most 50 Teams, by name and then Session. Divisions are listed by Session, then name. Teams that dropped out, and any the league places at another Facility, are left out. Nothing a person types is sent to the league, whose search treats `%`, `_` and `[ ]` as wildcards. If the wildcard ever stops working and the list comes back empty, the Directory reads it as 36 searches by first letter or digit instead. Craig chose this on 2026-10-13, replacing the scan of the coming week's day schedules chosen on 2026-10-10, which missed every Team without a game that week.

A request ends after six seconds and the site waits seven, so when the league hangs the site gets this backend's 503 `league_unavailable` and does not take the backend itself to be down. With no list on hand, the Directory can use all six seconds. Once the Directory has a list, it gives each refresh at most three seconds. An earlier request deadline still applies.

If a refresh times out or the league returns an error, the Directory serves the last list and logs `directory_stale` once. For one minute after the failure, lookups use that list immediately. The next lookup after that minute tries again. Newly registered Teams can stay out of search results until a refresh succeeds.

The league normally lists the current Session. If it lists no Teams, the Directory waits five minutes before trying again. It keeps the last nonempty list and logs `directory_stale`. With no such list, it serves the empty one and logs `team_list_empty`.

## The next Session

A Session link is good for one Session. Once a Team in it has no game left to play, and it has played its division's number of games or gone eight days without one, the link adds one all-day notice, "ROVERS: this Session is over", which links to the site's `/soccer` page with every Team ID of the link as `after` (`/soccer?after=123456&after=654321`).

For both Session links and Member links, a game waiting for a field or opponent holds back that Team's notice if its kickoff is at or after the time of the schedule check. A missing, unreadable or past kickoff on a pending game does not delay the notice.

The notice goes on the day after the Team's last game, or, when only the eight quiet days say the Session is over, on the day they are up, so it does not first appear a week in the past. A Team whose link also holds a Team by the same name in a later Session gets no notice and is left out of `after`, since the calendar does get next Session's games. That address is `LINK_BASE_URL` without its `link/`; when `LINK_BASE_URL` does not end in `/soccer/link/`, no notice is added. The league's `GET /division_seasons/{id}` supplies the number of games and the game length. When that lookup fails or runs out of time, the notice waits for a later fetch (a `session_over_check_failed` log line) and the calendar still answers. A download never gets the notice, and the link itself never follows a Team into its next Session.

`GET /teams/{teamID}/next` is what that page asks. It looks in the Team list for the Team's name, trimmed and ignoring case, in the earliest later Session that has it, leaving out Teams that dropped out and one-day events such as a Saturday tournament. `follow` is exactly one such Team, with the same coach; `ask` is one or more for the person to choose from, each marked `same_coach` or not; `none` is none yet, with the same coach's Teams under other names in `similar` when there are no more than three; a coach id with more is the league's own club Teams, so none of them is offered. The coach is compared, never named: no answer or log line carries a coach id. Measured on 2026-10-12, the same name and coach found a Team's next Session 86% of the time.

## Member links

A Member link is a signed-in Member's own calendar address, which follows their Teams from one Session to the next. The site keeps the Member's Remembered teams, at most ten, and serves the address; nothing about a Member is stored here. Each Remembered team is its Team IDs, newest first, at most two, so one calendar combines at most 20. On every fetch the site sends them to `POST /feeds`:

```json
{"teams": [["223344", "123456"], ["654321"]]}
```

and gets back the calendar text and the Remembered teams as they now are, which it keeps when they changed:

```json
{"calendar": "BEGIN:VCALENDAR…", "teams": [["334455", "223344"], ["654321"]]}
```

The site can add `"google_events": true` to the request to get [Google Calendar event bodies](#google-calendar-events) in the same answer. The `google_events` list holds every game, played and remaining, in calendar order. Each body matches what `POST /events` would return for that game, with no extra reads from the league. End-of-Session notices stay in `calendar` alone. With no games the list is `[]`. If the site omits the field or sends `false`, the answer has only `calendar` and `teams`.

First, each Remembered team's newest Team ID goes through the next-Session finder (`GET /teams/{teamID}/next`), at most four at a time within two seconds. On `follow`, the new Team ID goes in front and only the two newest are kept, so the calendar keeps the Session before and gets the new Team's games as soon as the league posts them, and anything older drops off. A check that fails or runs out of time leaves that team as it is until a later fetch and writes a `follow_check_failed` line, never `league_unavailable`, because the calendar still answers. A Team ID the league no longer knows has nowhere to go, and a team never follows into a Team the Member already keeps as a Remembered team of its own, or into one that an earlier team in the list follows into on the same fetch.

Each fetch reads every Team afresh, and a Team the follow check has read is not read again for the calendar. So when the league stops answering after the follow check has read every Team the calendar needs, the calendar still answers. Only a whole answer is used again: after a failed read, the calendar asks the league for that Team once more.

The calendar, named "Let's Plan Soccer", holds every game, played and remaining, of every Team ID, titled as a Session link's are. It fails as a Session link does: a 503 when the league fails for any Team, and an empty calendar when the list is empty or the league knows none of its Team IDs. When a Remembered team's Session is over and there was no Team to follow, its newest Team ID gets the end-of-Session notice, worded for a Member: next Session's Team, picked on `/soccer?after=…`, joins this same calendar. A Remembered team's older Team ID is the Session before, so it never gets the notice or goes in `after`.

The site runs the daily iCloud and Google Calendar updates separately. Each run sends one `POST /feeds` request for each Member who has Remembered teams and turned on that update ([the-lobby#420](https://github.com/CraigDevJohnson/the-lobby/issues/420)). Only the Google run sets `"google_events": true`. The site [adds new games](https://github.com/CraigDevJohnson/the-lobby/issues/103) that start at or after the run begins and includes every end-of-Session notice. It also [updates a game the league moved](https://github.com/CraigDevJohnson/the-lobby/issues/105), even if the new start is before the run.

The site detects a move by comparing the start (`DTSTART;TZID=America/Denver:20261121T191500`) and the field (the first line of the description) with the values it saved. A change to either format would look like every game had moved, so a test checks both.

## Google Calendar events

A signed-in Member with access can have the site write the games they ticked straight into a Google calendar they pick, when they press Add. The site does all the Google work and holds the Member's Google access; this backend never sees a Google token. It sends `POST /events` the same body as `POST /calendar` and gets back the same games as Google Calendar event bodies, `{"events": [...]}`, which it inserts, or updates when the event is already there:

- The same title, description, place, duration and Mountain time as a download, with a 40-minute pop-up reminder, `"status": "confirmed"` and a private `game_id` property.
- The event ID is the league's numeric game ID, as craigdevjohnson.com's earlier Let's Plan Soccer used, so a game added there is updated rather than added twice. Google allows only `0-9` and `a-v` in an ID, and at least 5 of them, so any other key, such as a shorter game ID or the `20261108T1830-North Court` kept for a game the league gave no ID, is `lps` followed by the key in lowercase, unpadded base32hex.

It fails as a download does, with nothing left out.

## Logs

One JSON line per request with the route pattern (never the path, so link tokens and searches stay out), status, timing and user agent. The route of each `POST` says which output a person chose; the user agent on `/links/{token}` says which calendar app fetched a link. A Member link's secret never reaches this backend. Each [league check](#the-league-check) writes one `league_check` line.

## Boise historical archive

The archive preserves public Boise game schedules, registrations, official standings and the league's published player-ID leader entries. A failed date or missing score stays unknown. Historical registrations with the same name retain their own IDs. The archive runs independently of the calendar backend.

The [collector](docs/operations/boise-collector.md) keeps SQLite, sanitized source evidence and coverage reports. The [local explorer](docs/operations/boise-explorer.md) browses the dataset on loopback. Its team filter finds games by either participant ID even when the league omits the registration details. Adding an opponent ID compares two registrations and summarizes their meetings from the reported scores. Games can be exported to CSV one page at a time or as every match for the filters. The collector runs on Python 3.11 or newer with the standard library. The [Bruno requests](docs/research/bruno-collector-bridge.md#manual-checks) remain available for manual checks.

Explorer Coverage checks the last successful snapshot for each source and lists failed checks separately from files skipped at its 16 MiB read limit. The explorer, report and archive publisher share the same evidence path, SHA-256 and JSON object checks. Publication also enforces its 64 MiB limit and checks the fields each source may retain.

The saved coverage report checks every snapshot and includes earlier warnings and evidence failures. For comparisons it keeps the response, game observations and standings from each source's last successful snapshot in memory. A failed refresh leaves that snapshot in use and marks it stale. The inventory still counts every game ever observed.

The [migration runbook](docs/operations/archive-migration.md) covers portable generations and the separate private AWS worker. Each import verifies a complete restore. A protected GitHub Actions workflow can admit a bounded refresh, inspect its status, resume its remaining work or retire it with its accepted observations and gaps. The scheduler starts disabled and the worker checks collection permission before contacting the league. After the approved bootstrap, merged archive infrastructure changes go to dev first and require approval for production. Each environment’s committed image digest selects its worker, including replacements. During cutover, dev rehearses the import with collection off and production receives the first live observations. The Lobby archive workspace remains a later delivery.

A hosted job refreshes the divisions with a game in its dates and those in the league's upcoming catalog, which drops a division when its registration closes. So it also follows divisions that have a coming game, soonest first, and divisions that have not started to play, for six weeks after the catalog last listed them. These take only the requests left below the job's budget less ten.

Each new scheduled refresh has [150 attempts](docs/operations/archive-migration.md#check-a-daily-refresh). One catalog, 14 Boise dates and 125 divisions use 140. Retries and interrupted requests count against the same budget. Manual jobs still start with at most 100 attempts. If work remains at the limit, the job pauses and reports the age of its last verified archive. Later dates queue until the job finishes or an operator retires it.

The worker returns its [peak resident memory](docs/operations/archive-migration.md#check-worker-memory) in `peak_rss_kib` with each job result.

### What the archive shows

From November 4 to December 15, 2026, the collector recorded 199,667 observations of 94,708 games. We verified archive generation `8d5bda7676ed` on 2026-12-15. The December 2–15 refresh reached its 100-request limit with 40 divisions pending. To repeat the counts, run the four [calendar examples](docs/operations/boise-explorer.md#calendar-examples) in **Query**.

- **Moves.** Of 93,562 game IDs seen more than once, five showed different kickoff times with the same opponents. Three also changed fields. The archive cannot reliably identify a move under a new ID.
- **Missing games.** Eight of 1,214 IDs disappeared from the next listing of the same division. Six still appeared in another division's latest list. No game had a nonnumeric result or lost its field. None of these observations confirms a cancellation. Ordinary scans skip successful days, and only 79 of 3,863 divisions had repeat listings, so disappearances can go unobserved.
- **Lengths.** Across the four highest-numbered Sessions, 172 of 178 divisions listed 45 minutes and six listed 35. The newest Session had no recorded games. Of its 53 divisions, 13 returned empty lists and 40 had only catalog details when the refresh stopped. In all six shorter divisions, the minimum gap to the next kickoff on the same field was 35 minutes. Using 45 minutes for those games would overlap the next booking by 10 minutes.
- **Pending details.** At first sight, 0 of 94,708 games (0%) had a time but lacked a field or opponent. Only 713 were first seen before kickoff. No pending games appeared later either, so there is no sample for a median or 90th percentile of hours to kickoff.

## Running it

The calendar server needs Go (see `go.mod`) and [Task](https://taskfile.dev). For `task ci`, install the [additional prerequisites](CONTRIBUTING.md#working-on-it). The task tests collection against local fixtures. Only the explorer's JavaScript syntax check uses Node.js.

```sh
task run          # http://127.0.0.1:8081 (SOCCER_ADDR to change)
task ci           # secret scan, gofmt, vet, Go and collector tests, govulncheck, and the OpenTofu checks below
task lambda       # dist/soccer.zip for provided.al2023 on arm64
task infra:check  # check formatting, validate and test infra/, infra/bootstrap and infra/archive offline

go run ./cmd/soccer league-check  # ask the league once; exits 0 or 1
```

| Variable | Meaning |
|---|---|
| `LEAGUE_BASE_URL` | The league's schedule service; defaults to `https://lps-api-prod.lps-test.com` |
| `LEAGUE_FACILITY_ID` | The Facility in the league's `GET /facilities` list; defaults to `4`, Boise |
| `LINK_BASE_URL` | Public address Session link tokens are appended to, such as `https://craigdevjohnson.com/soccer/link/`; when unset, `POST /links` returns only the token |
| `LAST_KNOWN_BUCKET` | The archive bucket that holds the [last known games](#last-known-games); when unset, there are none |
| `SOCCER_ADDR` | Local listen address |

## Deploying it

`infra/` defines the Lambda function, its Function URL, its log group, the league check's schedule and three alarms. The function grants the site's role permission to call the URL, and the schedule permission to start it. Dev and production each use their own inputs in `infra/environments/`.

On every pull request, [CI](.github/workflows/ci.yml) runs separate jobs for Go, the collector, the archive worker image and infrastructure without AWS access. `Deploy` builds `main`, applies dev, then applies production once Craig approves it in GitHub. A one-time manual apply of `infra/bootstrap` creates the deploy roles. On a computer, `task infra:plan` (`ENV=prod` for production) is for testing. [docs/operations/deploy.md](docs/operations/deploy.md) has the details and the one-time setup.

## Contributing

Issues and pull requests are welcome; [CONTRIBUTING.md](CONTRIBUTING.md) has the conventions. Report a security problem privately, as [SECURITY.md](SECURITY.md) says.

## Licence

MIT
