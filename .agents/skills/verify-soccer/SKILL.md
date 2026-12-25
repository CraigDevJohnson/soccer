---
name: verify-soccer
description: "Drive the Let's Plan Soccer backend (this repo's Go/Chi server, one Tool behind The Lobby) over HTTP the way the site and calendar apps call it: on a free local port, against a stand-in for the league, with proof kept under .verify/. Use it to show that a change to a route, a calendar, a Session link, a Member link, the next-Session finder or the scheduled league check works in the running server, or when asked to verify, smoke-test or demo the soccer backend."
---

# Verify the Let's Plan Soccer backend

This skill starts the real backend on this computer, sends it the requests the site sends, and keeps what came back as proof. Use it after a change to `cmd/` or `internal/`, before you say the change works. `task ci` tests the code. This drives the running server.

Read [`features/README.md`](features/README.md) next. It is the map: one file per feature, each with the commands that drive it and the end state that proves it.

Run every command from the root of the checkout. The helper is `.agents/skills/verify-soccer/scripts/verify`. It needs Go (the version in `go.mod`) and Python 3.11 or newer. It uses no packages, no credentials and no network beyond loopback. A first build may download Go modules.

One proof is one run through these steps, each a section below:

1. Launch, and wait for `ready`.
2. Run the doctor.
3. Drive the feature with its recipe in `features/`, its `Control` step included.
4. Run the promises check, after the last request.
5. Clean up, then confirm that `evidence` says `proof: whole` and exits 0.
6. Report the run id and the step files that show the action and its result.

## What it drives

- **Surface.** The backend's HTTP routes, as `README.md` lists them. In production only the site calls them, with signed requests, and calendar apps reach `GET /links/{token}` through the site. Locally there is no sign-in: the server answers any request to its port.
- **The league.** The backend reads Teams from the league's schedule service. Here it reads a stand-in, `scripts/league_standin.py`, named to the backend through `LEAGUE_BASE_URL`, the variable the README documents. The stand-in answers the three reads the backend makes, in the shape the client's own tests hold (`internal/league/client_test.go`, `division_test.go`), with the invented Teams of `scripts/league_seed.json`. The real league is never contacted: the backend also runs with a proxy that answers nobody, so a change that stops reading `LEAGUE_BASE_URL` fails the launch and reaches nothing.
- **State.** The backend stores nothing. Its memory keeps the Team list for an hour and each division's facts for six. `verify restart` empties both.

## Launch

```sh
.agents/skills/verify-soccer/scripts/verify launch
```

This builds `./cmd/soccer`, starts the league stand-in and then the backend, each on a free loopback port, and runs the doctor. It is ready when the last line starts with `ready: the doctor passes` and the exit code is 0. The lines above it give the run id, both addresses and the evidence folder. Ready means usable: a Team has been read through the backend from the stand-in. There is no data folder, migration or seed step, because the backend stores nothing. Both servers keep running after `launch` returns, each in a session of its own, until `cleanup` stops them.

`task run` serves the same package on `http://127.0.0.1:8081` (`SOCCER_ADDR` moves it). The helper does not use it, for two reasons. Port 8081 may be someone else's session. And `task run` puts the server two processes down (`task`, then `go run`, then the binary), so stopping `task` leaves the server running. The helper starts the binary itself and holds its PID.

- `--run-id NAME` names the run. The default is the time and four random characters.
- `--link-base-url URL` sets the backend's `LINK_BASE_URL`. The default is `https://lobby.invalid/soccer/link/`, an invented address in the shape the end-of-Session notice needs. `--link-base-url ''` leaves it unset.

When a launch fails, it stops what it started, prints why and exits 1. If the reason is `go build failed`, the checkout does not build as it stands: report that, and do not work around it. To tear a launched run down, see Cleanup.

## Doctor

```sh
.agents/skills/verify-soccer/scripts/verify doctor
```

Run it first whenever anything looks off: a refused connection, an answer that makes no sense, a change that seems to have no effect. It changes nothing in the instance: it sends `GET /healthz` and one Team read, and adds its findings to `doctor.txt`. It prints one line per check and ends with `worth driving` (exit 0) or `not worth driving` (exit 1).

| Check | What it answers |
|---|---|
| `state` | Which run is this, and when was it launched? This line never fails: when the run's state cannot be read, the doctor stops with an error before it. |
| `backend` | Does the process this run started still run the binary this run built? |
| `port` | Is the server on the run's port that process? The probe carries a one-time user agent, and must show up in the log that process writes. This is what stops you from driving someone else's server. |
| `build` | Are `go.mod`, `go.sum`, `cmd/` and `internal/` unchanged since the build? Test files and `testdata/` are not in the binary and do not count. After an edit, clean up and launch again. |
| `league` | Is the stand-in this run's? The line also says what the stand-in is told to fail, forget or post. |
| `wiring` | Does a Team read through the backend reach this run's stand-in? |
| `seed` | Are played games still in the past and remaining games in the future? Dates are fixed at launch, so a run fails here once its first remaining game, seven days after the launch day, has started. |

There is no sign-in to check locally.

## Drive

Every request goes through the backend's own routes, as the site sends them. The route paths are the handles. The league check has no route: a schedule's event or a command starts it. Seven commands do the driving.

```sh
# Send one request and record it. --as names the answer for later commands.
.agents/skills/verify-soccer/scripts/verify request GET '/schedule?team=123456&team=654321' --as link-seen

# {NAME.field} takes a value from an earlier answer. {seed.NAME} takes one from the seed.
.agents/skills/verify-soccer/scripts/verify request POST /links --as link --json '{"team_ids":["123456","654321"],"excluded":["9100004"],"since":"{link-seen.as_of}"}'
.agents/skills/verify-soccer/scripts/verify request GET '/links/{link.token}.ics' --as fetch --ua 'CalendarApp/1.0 (verify-soccer)'

# Check a recorded answer. Exit 1 when any check fails.
.agents/skills/verify-soccer/scripts/verify expect fetch --status 200 --game '9100003=KICKERS vs ROVERS - Field 3' --no-game 9100004 --event-count 3 --asked /teams/123456

# List the events of a recorded calendar.
.agents/skills/verify-soccer/scripts/verify events fetch

# Change what the league answers, then put it back.
.agents/skills/verify-soccer/scripts/verify league fail /teams/654321
.agents/skills/verify-soccer/scripts/verify league heal

# Start the same backend again with empty memory.
.agents/skills/verify-soccer/scripts/verify restart

# Run the league check: as a command, then as Lambda runs it on the schedule's event.
.agents/skills/verify-soccer/scripts/verify check --as check-ok
.agents/skills/verify-soccer/scripts/verify invoke '{"task":"league-check"}' --as check-lambda
```

- `request METHOD PATH` takes `--json TEXT` for a body, `--ua TEXT` for the user agent, `--header 'Name: value'`, `--body-size BYTES` for a body of that size, and `--full` to print the whole answer. It prints the status, the answer, the lines the backend logged and what the backend asked the league. Any status is exit 0; no answer at all is exit 2.
- `expect NAME` reads the newest answer of that name since the last `league reset`, which is how every recipe begins. An older one is from another recipe, or from an earlier pass of this one, and the check fails and says so. It checks the answer: `--status`, `--header NAME=VALUE`, `--json PATH=VALUE`, `--json-len PATH=N`, `--contains`, `--not-contains`. It checks a calendar: `--game ID[=TITLE]`, `--no-game ID`, `--event TITLE`, `--no-event TITLE`, `--event-count N`. With `--in PATH` the text and calendar checks read a text field of a JSON answer, such as `calendar` from `POST /feeds`. It checks side effects: `--logged MSG` and `--not-logged MSG` for the backend's log lines, `--logged-field MSG.FIELD=VALUE` for one field of such a line, such as `'request.ua=CalendarApp/1.0 (verify-soccer)'`, and `--asked PATH`, `--not-asked PATH` and `--league-requests N` for what reached the league. `--restarted-since OTHER` checks that another backend process gave this answer than the one recorded as OTHER, so that a `restart` came between. A JSON path is dotted, with list indexes and picks: `teams.0.name`, `games[id=9100003].remaining`. Types count: `false` is not `0`, and a value in quotes is that text alone (`'teams.0.season="173"'`); without quotes, `173` takes the number and the text.
- `expect NAME --control` is for an answer made without the user's action. It turns the checks round: every check given must fail. It exits 0 when all of them fail and 1 when one passes. See Evidence.
- `check` runs `soccer league-check` with the binary of this run, in a process of its own, against the stand-in. Its answer is `{"exit_code": N}`, for `expect NAME --json exit_code=0`.
- `invoke EVENT...` runs that binary as Lambda does, against a stand-in for the Lambda Runtime API, and gives one process the events in order. Its answer has one entry in `answers` for each event: the `event`, the `response` or the `error`, the lines it `logged` and its `league_requests`. So `--json answers.1.logged.0.result=failed` reads the second event alone.
- On an answer of `check` or `invoke`, `expect` takes `--json`, `--json-len`, `--contains`, `--logged`, `--logged-field`, `--asked` and their opposites. `--status`, `--header` and `--restarted-since` need an HTTP answer and stop with an error.
- `league` takes `fail PATH` (the league answers 503 there), `throttle PATH` (429 with `Retry-After: 120`), `forget PATH` (the league's own not found), `post GAME_ID` (lists a game the seed withholds), `archive DAYS` (the archive's last known games, checked that many days ago; missing until then), `heal` (clears path overrides), `reset` (heal, withhold again, and begin a recipe) and `state`. A path is a league path: `/teams/654321`, `/teams/search_teams`, `/division_seasons/110047`.
- After a throttled request, `league heal` clears the stand-in's reply. The backend remembers the pause until it expires or you run `restart`. Run `league heal` and `restart` before using `doctor` again, since its probe must reach the league.
- `--run RUN_ID` on any command picks the run. See Side by side.

The feature files hold the full recipes, with the real Team IDs, game IDs and expected titles.

## Evidence

Every run writes its proof under `.verify/<run id>/` at the root of the checkout, as it goes. Git ignores the folder; never commit it.

| File | What it holds |
|---|---|
| `steps/NN-name.txt` | One step: the request as sent, the answer, the lines the backend logged for it and the requests it sent to the league |
| `steps/NN-name.body` | The answer's body, byte for byte |
| `steps/NN-name.json`, `steps.jsonl` | The same step as data, and the list of steps in order |
| `backend.log` | The backend's own log for the whole run, the lines of `check` included |
| `lambda.log` | The log of the processes `invoke` ran. When the function refuses an event, the Go runtime library adds a line that is not JSON, so these lines are kept apart and `promises` does not read them |
| `league.log` | Every request the backend sent to the league stand-in |
| `checks.log` | Every `expect` and `promises` result made while the run was live. A control's checks are listed as `EXPECTED FAIL`, or as `UNEXPECTED PASS` when one passed |
| `doctor.txt`, `promises.txt`, `cleanup.txt`, `summary.txt` | The doctor's findings, the last promises result and the step it was run after, what cleanup stopped, the summary of the run. The summary counts the checks of `expect`, the controls and the promises apart, and its last line says whether the proof is whole |
| `run.json`, `build.log`, `seed.json` | The revision and sources fingerprint that were built, where the run keeps its scratch folder and which processes it started, the build output, the league as this run saw it |
| `standin.log` | Errors of the stand-in itself; empty when all is well |

Cleanup closes the evidence. On a stopped run, `expect` and `promises` still work with `--run RUN_ID` and print their result, but they say `not recorded` and add nothing to the folder, and `evidence` only reads it. Run every check that belongs to the proof before cleanup.

`evidence` exits 0 only when the proof is whole: every file is there, at least one check was recorded by `expect` and at least one by `expect --control`, no check failed, no control's check passed, and the promises check passed after the last `request`, `check` or `invoke`. The results of `promises` are in `checks.log` too, and count as neither: a run with a request and no `expect` proves nothing. Otherwise it exits 1, and its last line says what is wrong. A failed check stays in the record, so a run with one never becomes whole: find out why it failed, then take a new run for the proof.

Proof standards for this repo:

- Drive the route the site calls. Never call a Go function or a test helper in place of a route. The only stand-in is the league, at `LEAGUE_BASE_URL`, the boundary the backend already has for it.
- Record the action and the result. A `request` step does both. A check on the final answer alone is not a proof of the action that led to it.
- Check side effects next to the answer: what reached the league (`--asked`, `--league-requests`), what the backend logged (`--logged`, `--logged-field`), and what a later request sees, such as a fetch of a link made earlier.
- Show that the check can fail. Take an answer made without the user's action and run the checks that tell the two outcomes apart on it, with `--control`. In `features/session-link.md`, `default` is the fetch of a link made with nothing unticked:

  ```sh
  .agents/skills/verify-soccer/scripts/verify expect default --control --no-game 9100004 --event-count 3
  ```

  It exits 0 only when every check given fails, and it records them as expected failures. A check that passes there cannot tell the two answers apart, so it exits 1. A check with nothing to read is an error (exit 2), never a failed check: no answer under that name since the recipe began, no calendar where events are checked, no JSON where a value is checked, no value at the path given. Every feature file has a `Control` step with the answer to use and the lines to expect.
- Run the promises check before cleanup:

  ```sh
  .agents/skills/verify-soccer/scripts/verify promises
  ```

  It reads the whole run and fails when a backend log line is not JSON, when a request line carries anything but one of the router's route patterns, when a line its request logged carries its path, a search, or the choice it was sent (the games ticked or unticked, or the Teams together, from a body or from a token), when a Session link token, any twelve characters of one, a query string or a coach id is in the log, when a coach id is in an answer, or when the league got anything but the backend's fixed, read-only requests.
- Show that the promises check can fail too. It needs no run:

  ```sh
  .agents/skills/verify-soccer/scripts/verify promises --self-test
  ```

  It plants one broken promise at a time in an invented log, such as a request line with `/teams/123456` in place of `/teams/{teamID}`, and requires the check for that promise to fail. Every line is `PASS`, and the exit code is 0.
- Quote evidence by path. The helper prints `{name.token}` in place of a Session link token. The step files hold the tokens themselves, made from the seed's invented Team IDs. Keep them out of pull requests and reports all the same.

## Cleanup

```sh
.agents/skills/verify-soccer/scripts/verify cleanup
.agents/skills/verify-soccer/scripts/verify evidence --run RUN_ID
```

`cleanup` stops the backend and the stand-in of the run and removes the run's scratch folder. It never stops a process by name. It stops a PID only while that PID's command line still carries the run's own scratch path or run id; otherwise it leaves the process alone and says so. Exit 1 and a `NOT CLEAN` line mean something may still be running. `cleanup --all` does the same for every live run of this checkout. A run is live while a process it started runs, whatever the shell's `TMPDIR` is: the evidence folder says which processes those are and where the scratch folder is. With nothing live, it says so, changes nothing and exits 0. Run it after every attempt, failed ones too.

Cleanup never touches `.verify/`. Afterwards, `evidence --run RUN_ID` lists what the run left and exits 1 if the proof is not whole (see Evidence). Use the run id that `launch` and `cleanup` printed. A stopped run is never picked by itself, so that a check cannot pass on an older run's evidence.

Evidence stays until someone removes it, and each run's step files hold its Session link tokens. Keep a run for as long as a report or a review points at it. After that, remove the stopped runs you made, by name:

```sh
.agents/skills/verify-soccer/scripts/verify prune RUN_ID
```

A live run is never touched: clean it up first. Exit 1 means a run it was told to remove was kept, and that run's line says why.

`prune --keep N` removes the evidence of every stopped run of this checkout but the N newest. That takes other people's runs too, and evidence that reports and reviews point at. Run it only when the user asks for exactly that.

## Helpers

Both scripts are executable and use the Python standard library only.

- `scripts/verify` is the one command to run. `verify --help` and `verify <command> --help` list every option. Commands: `launch`, `doctor`, `request`, `check`, `invoke`, `expect`, `events`, `league`, `restart`, `promises`, `evidence`, `runs`, `cleanup`, `prune`.
- `scripts/league_standin.py` is the league stand-in. `verify launch` starts it and `verify cleanup` stops it, so you seldom need to start it yourself. Started by hand, it serves on a free loopback port and does not return until it is stopped. So start it in the background, keep its PID, and stop that PID when you are done, all in one shell call, with its files in a folder outside the checkout:

  ```sh
  D="$(mktemp -d)"
  .agents/skills/verify-soccer/scripts/league_standin.py --run-id demo --seed .agents/skills/verify-soccer/scripts/league_seed.json --log "$D/league.log" --resolved "$D/seed.json" --port-file "$D/port.txt" &
  STANDIN_PID=$!
  i=0; until [ -s "$D/port.txt" ] || [ "$i" -ge 50 ]; do i=$((i + 1)); sleep 0.1; done
  curl -s "http://127.0.0.1:$(cat "$D/port.txt")/teams/123456"
  kill "$STANDIN_PID"; wait "$STANDIN_PID" 2>/dev/null
  rm -r "$D"
  ```

  The port file appears once the port is bound; the loop waits up to five seconds for it. The `curl` line is where your own requests go.
- `scripts/league_seed.json` is the seeded league: Teams, divisions and games, with game days counted from the day of the launch. `features/README.md` lists what each Team is for. Change both together, and keep every value invented: no real Team, coach id or person.

When the client in `internal/league` starts to read a new field or a new league route, add it to the stand-in and the seed in the same change. Until then the backend sees an old-shaped league here.

When the router in `internal/api/api.go` gets a new route, add its pattern to `ROUTES` in `scripts/verify` and map the route in `features/` in the same change. Until then `promises` fails on a request to it and names the pattern it does not know.

## Side by side

Two runs can be live at once, in one checkout or in several. Each run has its own run id, two free ports of its own, its own scratch folder in the system temp folder (under a name made from the checkout's path; `run.json` in the evidence folder says where) and its own evidence folder. The backend stores nothing, so runs cannot disturb each other.

- With one live run in the checkout, commands find it by themselves.
- With several, every command needs `--run RUN_ID` or `VERIFY_SOCCER_RUN`, and refuses to guess. `verify runs` lists them.
- Drive one run from one shell at a time. Its step numbers and log slices assume one driver.
- Never drive a server that this helper did not launch, the one on port 8081 included. It may be someone's session, reading the real league.

The servers keep running between commands. If your shell stops background processes when a command returns, join `launch`, the drive steps and `cleanup` into one command line.

## Not covered

These cannot be shown locally, or are not mapped yet. Do not report them as verified by this skill.

- **The deployed backend.** The Lambda service itself, the Function URL that only the site's role may call, the schedule that sends the league check's event, the metric filters, the alarms and `task infra:smoke`. They need AWS, a live system. `invoke` shows only what the binary does with an event it is given.
- **The site.** The Let's Plan Soccer page, sign-in, how the site serves Session links and Member links to calendar apps, and its Google and iCloud writes. They belong to The Lobby.
- **The league itself.** Whether the league's live answers still have the shape the client reads. Every proof here reads the stand-in. Showing it takes requests to the league, a third party, and its answers name real Teams. This skill makes none.
- **A moving clock.** A `since` later than now and a game that starts this very second, which nothing here covers. The Team list's hourly refresh and `directory_stale`, the six hours of division facts, the eight quiet days, the five minutes of an empty Team list. `go test ./...` holds them with its own clocks.
- **A slow league.** The six-second request deadline, the three seconds for division lookups and the two seconds for follow checks. The stand-in answers at once.
- **The Boise archive.** Only the file of last known games is stood in for, not the worker that writes it or S3's permissions. The collector, the local explorer and the archive worker image. Their checks are `task collector:test` and `task explorer:test`; the image needs Docker. None of it is mapped here.
