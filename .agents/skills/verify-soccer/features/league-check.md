# League check

Craig wants to know when the league's schedule service goes down and when it answers again, without waiting for a person to ask. Every 15 minutes the backend asks the league for a short Team list and for one Team in it, and writes one `league_check` log line that says `ok` or `failed`. The league alarm counts the `ok` lines.

## Sub-features

- `check-ok` passes when the league answers both requests in a shape the code reads.
- `check-search-down` fails when the league does not answer the Team list, and asks nothing more.
- `check-team-down` fails when the list answers and the Team read does not.
- `check-apart` keeps a failed check out of the `league_unavailable` lines, which count people's failed requests.
- `check-event` runs on the schedule's event on Lambda, where requests from the site still reach the routes and any other event is refused.
- `check-paused` honors the league's `Retry-After`: the next check fails without asking.
- `league-status` answers `GET /league` from what the backend last heard, and asks the league only when it has heard nothing recent.

## How to get to it (user POV)

- Wait. On Lambda, a schedule sends `{"task":"league-check"}` every 15 minutes, and the alarm emails Craig.
- Run one check by hand with `soccer league-check`. It exits 0 when the check passes and 1 when it fails.

The schedule, the metric and the alarm are in AWS and are not driven here.

## Driving it with verify

Preconditions:

- A run is live and `.agents/skills/verify-soccer/scripts/verify doctor` ends with `worth driving`.
- The stand-in is as seeded. Run `.agents/skills/verify-soccer/scripts/verify league reset`.

- **The league answers.** Run `.agents/skills/verify-soccer/scripts/verify check --as check-ok`. The check asks for the Teams under `B`, then for BANDITS, the first of them. Check it with `.agents/skills/verify-soccer/scripts/verify expect check-ok --json exit_code=0 --logged-field league_check.result=ok --asked /teams/search_teams --asked /teams/111222 --league-requests 2`.
- **The Team list fails.** Run `.agents/skills/verify-soccer/scripts/verify league fail /teams/search_teams`, then `.agents/skills/verify-soccer/scripts/verify check --as check-search-down`. Check it with `.agents/skills/verify-soccer/scripts/verify expect check-search-down --json exit_code=1 --logged-field league_check.result=failed --not-logged league_unavailable --asked /teams/search_teams --league-requests 1`. Put the league back with `.agents/skills/verify-soccer/scripts/verify league heal`.
- **The Team read fails.** Run `.agents/skills/verify-soccer/scripts/verify league fail /teams/111222`, then `.agents/skills/verify-soccer/scripts/verify check --as check-team-down`. Check it with `.agents/skills/verify-soccer/scripts/verify expect check-team-down --json exit_code=1 --logged-field league_check.result=failed --not-logged league_unavailable --asked /teams/search_teams --asked /teams/111222 --league-requests 2`. Leave the league failing for the next two steps.
- **Control.** Show that the `check-ok` check can fail: run its two telling checks on the answer from a failing league. Run `.agents/skills/verify-soccer/scripts/verify expect check-team-down --control --json exit_code=0 --logged-field league_check.result=ok`. With `--control` every check given must fail, and the command exits 0 when both do. It prints `EXPECTED FAIL exit_code is 0 (got 1)` and `EXPECTED FAIL the backend logged a league_check line whose result is ok (got "failed")`. If it exits 1, a check passed on the wrong answer and proves nothing; stop and repair the recipe.
- **A person asks meanwhile.** Read the same Team as the site does. Run `.agents/skills/verify-soccer/scripts/verify request GET /teams/111222 --as check-person`. A person's failed request writes `league_unavailable` and no `league_check` line. Check it with `.agents/skills/verify-soccer/scripts/verify expect check-person --status 503 --json code=league_unavailable --logged league_unavailable --not-logged league_check`. Put the league back with `.agents/skills/verify-soccer/scripts/verify league heal`.
- **The schedule's event.** Give one Lambda process the schedule's event, a request as the Function URL sends it, and an event nobody sends. Run `.agents/skills/verify-soccer/scripts/verify invoke '{"task":"league-check"}' '{"version":"2.0","rawPath":"/healthz","requestContext":{"http":{"method":"GET","path":"/healthz"}}}' '{"task":"other"}' --as check-event`. Check it with `.agents/skills/verify-soccer/scripts/verify expect check-event --json answers.0.response=null --json answers.0.logged.0.result=ok --json-len answers.0.league_requests=2 --json answers.1.response.statusCode=204 --json-len answers.1.league_requests=0 --json 'answers.2.error.errorMessage=unrecognized event' --json-len answers.2.league_requests=0`.
- **The league throttles.** Run `.agents/skills/verify-soccer/scripts/verify league throttle /teams/search_teams`, then `.agents/skills/verify-soccer/scripts/verify invoke '{"task":"league-check"}' '{"task":"league-check"}' --as check-paused`. The first check gets a 429 with `Retry-After: 120`. The second fails without a request. Neither is an error to Lambda. Check it with `.agents/skills/verify-soccer/scripts/verify expect check-paused --json answers.0.response=null --json answers.0.logged.0.msg=league_retry_after --json answers.0.logged.1.result=failed --json-len answers.0.league_requests=1 --json answers.1.response=null --json-len answers.1.logged=1 --json answers.1.logged.0.result=failed --json-len answers.1.league_requests=0`. Put the league back with `.agents/skills/verify-soccer/scripts/verify league heal`.
- **The page asks.** Run `.agents/skills/verify-soccer/scripts/verify restart`, then `.agents/skills/verify-soccer/scripts/verify league fail /teams/search_teams` and `.agents/skills/verify-soccer/scripts/verify request GET /league --as status-down`. It answers 200 with `answering` false and writes no `league_unavailable` line. Run `.agents/skills/verify-soccer/scripts/verify league heal`, read `/teams/111222` with `--as status-person`, and ask again with `--as status-up`: `answering` is true at once, because the Team read heard the league.
- **Proof.** Check the log and the league's requests. Run `.agents/skills/verify-soccer/scripts/verify promises`. Every line is `PASS`. The one about the league shows that a check sends only fixed, read-only requests.

## Gotchas

- `check` and each `invoke` start a process of their own, with empty memory. A pause set in one does not reach the other, or the running backend. To show that a pause holds, give one `invoke` both events.
- `promises` needs at least one `request` in the run. A run with only `check` and `invoke` steps fails it.
- The check reads the first Team the league lists under `B`. In the seed that is BANDITS, `111222`. If the seed's order or names change, change the Team ID here.
- A `failed` check exits 1 as a command and returns no error on Lambda. A Lambda error would count as a crash and run the event again.
- Not driven here: a list with no Team in it, a list whose rows have no ID or name, and a league slower than the check's eight seconds. `go test ./internal/league/` holds them.
