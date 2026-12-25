# Let's Plan Soccer verification map

This directory is the maintained source for verifying what the Let's Plan Soccer backend does for the site and for calendar apps. Read this index before driving the backend, then use the matching feature file as the recipe. `README.md` at the root of the repo is the specification the recipes follow.

## Baseline preconditions

- Run every command from the root of the checkout.
- Launch with `.agents/skills/verify-soccer/scripts/verify launch` and wait for `ready: the doctor passes`.
- Run `.agents/skills/verify-soccer/scripts/verify doctor` and require `worth driving`.
- The league is the stand-in, with the seeded league below. Never point a run at the real league.
- Start each recipe from the state its `Preconditions:` name. `.agents/skills/verify-soccer/scripts/verify league reset` puts the stand-in back as seeded and begins the recipe: an answer recorded before it no longer counts for `expect`, `events` or `{name.field}`, so a check cannot pass on an earlier recipe's answer, or on an earlier pass of the same one. `.agents/skills/verify-soccer/scripts/verify restart` empties the backend's memory.
- Never drive a backend that this run did not launch.

### The seeded league

Every Team, division, game and coach id is invented (`scripts/league_seed.json`). The Facility is Boise, `4`. Session 173 is the current Session and 174 the next. Session 172 has ended: the league still answers for its Teams by Team ID, but no longer lists them.

| Team ID | Team | Session | Division | What it is for |
|---|---|---|---|---|
| `123456` | ROVERS | 173 | Coed Over 30 B Sun, `110046` | The person's Team: two played games, three remaining, one not scheduled, one withheld |
| `654321` | KICKERS | 173 | Coed Over 30 B Sun, `110046` | A second Team to combine; plays ROVERS |
| `111222` | BANDITS | 173 | Coed Over 30 B Sun, `110046` | An opponent; its next Session is the person's choice (`ask`) |
| `444555` | QUITTERS | 173 | Coed Over 30 B Sun, `110046` | Dropped out: left out of searches and divisions |
| `135790` | OWLS | 173 | Mens Open Tues, `110047`, two games each | Its Session is over |
| `135791` | HERONS | 173 | Mens Open Tues, `110047` | The opponent of OWLS; its Session is over too, and the one HERONS of the next has another coach (`ask`) |
| `555666` | VISITORS | 173 | at another Facility | Reads as not found |
| `223344` | ROVERS | 174 | Coed Over 30 B Sun, `210046` | The next Session of `123456`: same name, same coach (`follow`) |
| `223399` | ROVERS | 174 | Saturday Cup, `210090` | A one-day event with 35-minute games, excluded by the next-Session finder |
| `223398` | JETS | 174 | Saturday Cup, `210090` | The Cup opponent of ROVERS |
| `311221` | BANDITS | 174 | Coed Over 30 B Sun, `210046` | Another coach than `111222`; first by division and by Team ID |
| `311222` | BANDITS | 174 | Mens Open Tues, `210047` | Same coach as `111222` |
| `335790` | NIGHT OWLS | 174 | Mens Open Tues, `210047` | The coach of OWLS under a new name (`similar`) |
| `335791` | HERONS | 174 | Mens Open Tues, `210047` | The name of `135791`, another coach; no games yet |
| `100001` to `100007` | KICKERS, QUITTERS, HERONS, HERONS, BANDITS, JETS, ROVERS | 172 | Coed Over 30 B Sun, `100046` | The Session before of `654321`, `444555`, `135791`, `335791`, `311221`, `223398` and `223399`, so that a Member link can hold 20 Team IDs |
| `999999` | none | | | A Team ID the league does not know |

| Game ID | Day, counted from the launch | Boise time | Field | Home vs Away |
|---|---|---|---|---|
| `9000001` | 70 days before | 18:30 | 1 | KICKERS (`100001`) vs QUITTERS (`100002`) |
| `9000002` | 70 days before | 19:15 | 1 | HERONS (`100003`) vs BANDITS (`100005`) |
| `9000003` | 63 days before | 18:30 | 1 | HERONS (`100004`) vs JETS (`100006`) |
| `9000004` | 63 days before | 19:15 | 1 | ROVERS (`100007`) vs KICKERS (`100001`) |
| `9100001` | 14 days before | 19:15 | 3 | ROVERS vs KICKERS |
| `9100002` | 7 days before | 20:00 | 1 | BANDITS vs ROVERS, final score `5 - 3` |
| `9100003` | 7 days after | 19:15 | 3 | KICKERS vs ROVERS |
| `9100006` | 10 days after | 19:15 | 2 | KICKERS vs BANDITS |
| `9100004` | 14 days after | 18:30 | 1 | BANDITS vs ROVERS |
| `77` | 21 days after | 20:45 | North Court | ROVERS vs BANDITS |
| `9100007` | not scheduled | | 2 | ROVERS vs KICKERS; left out everywhere |
| `9100008` | 28 days after | 19:15 | 2 | KICKERS vs ROVERS; withheld until `league post 9100008` |
| `9200001` | 21 days before | 19:15 | 4 | OWLS vs HERONS |
| `9200002` | 14 days before | 20:00 | 4 | HERONS vs OWLS |
| `9300001` | 42 days after | 19:15 | 3 | ROVERS (`223344`) vs BANDITS (`311221`) |
| `9400001` | 49 days after | 09:00 | 2 | ROVERS (`223399`) vs JETS, ending at 09:35 |

The dates are fixed when a run launches. `{seed.g9100003_start}` in a command is that game's start as a calendar writes it, such as `20261206T191500`. Each scheduled game has `_start`, `_end`, `_date`, `_next_date`, `_start_rfc3339` and `_end_rfc3339`. The end values use the home Team's division length. `seed.json` in the evidence folder lists every value.

## Driving conventions

- Treat every command as literal. Keep quotes, names and flags unchanged.
- Send requests with `verify request`. It sends what the site sends: the method, the path and query percent-encoded, and a JSON body.
- Name each answer with `--as`. Later commands refer to it: `expect NAME`, `events NAME`, and `{NAME.field}` inside a path or a body, such as `{link.token}` and `{link-seen.as_of}`. A name belongs to one recipe. When two would share one, put the feature in front of it, as in `find-down` and `next-down`.
- Use the route paths, Team IDs and game IDs as handles. Never copy a Session link token by hand.
- Change the league with `verify league`, and put it back with `league heal` before the next step. `league reset` belongs at the start of a recipe only.
- Drive one run from one shell at a time.
- Do not remove proof during cleanup. `verify cleanup` leaves `.verify/` alone.

## Proof and skip reporting

- Capture the action and the resulting state, not only the final answer. A `request` step records both, with the backend's log lines and the requests it sent to the league.
- A calendar proof names the game IDs and titles it expects and the ones it must not hold.
- A proof of the league check uses `verify check` for the command and `verify invoke` for the schedule's event. Each records a step, as `request` does.
- A proof of what reached the league uses `--asked`, `--not-asked` or `--league-requests`.
- A proof that a restart changes nothing uses `--restarted-since NAME`: another backend process gave this answer than the one recorded as NAME.
- A proof of an alert line uses `--logged`, such as `league_unavailable`. A proof of one field of a log line uses `--logged-field`, such as `'request.ua=CalendarApp/1.0 (verify-soccer)'`.
- A proof shows that its check can fail. Each recipe has a `Control` step: it runs `expect NAME --control` on an answer made without the action, with the checks that tell the two outcomes apart. It exits 0 only when every one of them fails.
- A check compares types: `remaining=false` is not `0`. A value in quotes is the text alone, so `'teams.0.season="173"'` fails on the number 173, while `teams.0.season=173` takes both.
- Every proof ends with `.agents/skills/verify-soccer/scripts/verify promises`, all checks passing, after the last step that drives the backend.
- Report the run id, the feature and sub-feature IDs, and the step files under `.verify/<run id>/steps/`.
- Report an unreachable path with the attempted command and the unmet precondition.
- Do not report a skipped entry point as verified through a different path.

## Feature entry contract

Each feature file starts with an H1 title and one paragraph describing the behavior a person or a calendar app sees. It then uses exactly four H2 sections in this order.

1. `Sub-features` lists short IDs with one line for each behavior.
2. `How to get to it (user POV)` lists every entry point: what the person does on the site, and the call the site then makes here.
3. `Driving it with verify` starts with `Preconditions:` and uses labeled bullets that pair each action with an exact command and an observable result.
4. `Gotchas` lists traps that can waste or invalidate a verification run.

Keep implementation details out of the map. Name only user paths, stable handles, required state, commands and observable proof.

## Features

- [Find a Team](./find-a-team.md) covers the Team ID lookup and results, the name search, division browsing, combining Teams, what is left out, and the errors, unknown routes included.
- [Choose games and download](./download.md) covers the default ticks, changed ticks, the .ics file, its titles and times, and the Google Calendar event bodies.
- [Session link](./session-link.md) covers making a link, a calendar app's fetch, final scores, games the league posts later, a failing league, and the end-of-Session notice, also when it has to wait.
- [The next Session](./next-session.md) covers `follow`, `ask` and `none`, one-day events, and the coach that is compared but never named.
- [Member link](./member-link.md) covers the calendar behind a Member link and Remembered teams moving on to their next Session.
- [Last known games](./last-known-games.md) covers the archive's games that the page may show while the league is down, their seven-day limit, and that no calendar gets them.
- [League check](./league-check.md) covers the scheduled check behind the league alarm: what it asks, when it passes and fails, and how a schedule's event and a command start it.

Not mapped yet: the Boise archive (collector, explorer, worker image). `SKILL.md` lists what cannot be shown locally.
