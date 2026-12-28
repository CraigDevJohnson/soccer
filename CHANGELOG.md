# Changelog

What changed in the Let's Plan Soccer backend, newest first. There are no
releases: a merge to `main` deploys, so changes are listed under the day they
merged. Dependency updates are left out.

## 2026-12-28

- The production Boise archive worker moves to the image dev runs, built from `main` at `3019677`. From the next daily run it holds less of the archive in memory and follows divisions between registration and their first game. Craig approves the production apply. The daily schedule does not change.
- The dev Boise archive worker moves to the image built from `main` at `3019677`. It is the first with bounded memory and with the rule that follows divisions between registration and their first game. Dev stays off. Production keeps its image until it gets the same one.

## 2026-12-27

- With `"google_events": true`, `POST /feeds` returns a Google Calendar event body for each game in a Member link's calendar without asking the league again ([the-lobby#420](https://github.com/CraigDevJohnson/the-lobby/issues/420)).
- The Boise archive's hosted jobs keep asking for a division after its registration closes, until it starts to play or six weeks pass with no schedule. Before, a schedule posted in that time reached the last known games only on the morning of the first game. These divisions use only spare requests, so a job's limit does not change. It takes effect with the next worker image.
- The Boise archive worker checks every snapshot and releases older responses as it goes. The same data and timestamp still produce identical coverage files. Job results now include the worker's peak resident memory in KiB.

## 2026-12-25

- A Member link holds ten Remembered teams, up from five ([the-lobby#343](https://github.com/CraigDevJohnson/the-lobby/issues/343)). Each keeps up to two Team IDs, so `POST /feeds`, `POST /calendar` and `POST /events` now take 20 Team IDs. `GET /schedule` and Session links stay at ten.
- The Boise archive worker gets 3,008 MB of memory, up from 2,048 MB. That is the most AWS allows in this account, which refused 4,096 MB. It holds the whole archive in memory and needs about 1,310 MB today. Daily runs are estimated to add about 13 MB each, so the old limit would last about two months and this one about four. Collection stays off and the schedule stays disabled.
- The production Boise archive worker moves to the image that writes the last known games file, the one dev runs. Craig approves the production apply. Collection stays off and the schedule stays disabled.
- The dev Boise archive worker moves to the image built from `main` at `604454a`, the first that writes the last known games file. This merge updates the dev worker, which stays off. Production keeps its image until it gets the same one.
- While the league is down, `GET /teams/{teamID}?last_known=true` can answer with the coming games the Boise archive last saw, marked with the time they were checked and at most seven days old. The archive worker writes them to one small file after each verified refresh. Downloads, calendar links and Google events never use them. Craig applies `infra/bootstrap` by hand before this merges, because the function's role now reads that file.
- The production Boise archive inputs no longer name the temporary staging access. The final generation was uploaded on 2026-12-24, then imported, verified and checked against its recovery copy on 2026-12-25, and the runbook records the result. This merge deploys nothing. Craig approves the role's removal plan separately.
- `task ci` now scans for secrets and for Go vulnerabilities the code can reach. Pull requests also run govulncheck, ShellCheck, hadolint, TFLint and Trivy. The secret scan allows one phrase in the archive plan where it skipped the whole file.

## 2026-12-24

- The production Boise archive inputs now name temporary staging access for the final generation. The runbook records Craig's approval of that one-time upload, the freeze of the Mac collector and the final export. This merge deploys nothing. The role's plan, which Craig approved, runs separately.
- The production Boise archive now names its worker image. It is the image dev runs, which the Soccer archive workflow copied into the production registry. This merge changes no resource. Craig approves the production worker plan separately, and the worker starts with collection off and a disabled schedule.
- `GET /league` says whether the league's schedule service is answering, so the site can warn before anyone looks a Team up. It answers from what the backend last heard and asks the league only when that is too old. A request now ends after 6 seconds, down from 8, so when the league hangs the site gets `league_unavailable` before it stops waiting at 7.
- The dev Boise archive inputs no longer name the temporary staging access. The rehearsal generation was uploaded, imported and verified in dev that day, and the runbook records the result. This merge deploys nothing. Craig approves the role's removal plan separately.
- The dev Boise archive inputs now name temporary staging access for one rehearsal generation, and the runbook records Craig's approval of that one-time upload. This merge deploys nothing. Craig approves the role plan separately.
- The dev Boise archive now names its first worker image, built from `main` at `1152131`. This merge deploys nothing. Craig approves the first worker plan separately, and the worker starts with collection off and a disabled schedule.
- The backend now checks the league every 15 minutes, and the league alarm watches the checks that succeed. This replaces the two-hour hold. The alarm goes off when no check has succeeded for 40 minutes, also when the check itself stops running. One failed check sends nothing. It sends an OK again, which now means that the league answered. The first deploy sends one ALARM and then an OK. `soccer league-check` runs one check on a computer.
- The deploy roles may now manage EventBridge rules named `soccer-<env>-*`, which can only run that deployment's function. The scheduled league check needs this. Craig applies `infra/bootstrap` by hand before the check merges.
- A league outage and a backend error now have separate alarms. The league alarm counts only `league_unavailable` answers, and the new `soccer-<env>-server-internal-error` alarm counts the backend's `ERROR` lines.
- One failed league request now holds the league alarm for two hours, so an outage sends one notice where it sent one for every request. The alarm no longer sends an OK, because it cleared whenever requests stopped. Dev's league alarm notifies nothing, since production asks the same league.

## 2026-12-22

- New daily Boise archive jobs allow 150 attempts. A budget pause shows the age of the verified snapshot when known. Manual jobs and jobs already in progress keep their limits.

## 2026-12-21

- The Mac collector and archive worker now make league requests directly in Python. They no longer require Node.js, npm or Bruno. The Bruno requests remain available for manual checks.

## 2026-12-18

- The local explorer exports every game that matches the filters in one CSV file. Games keeps the page export and adds **Export all N matching games** with progress and Cancel. A reload, failed request or changed count stops the export without saving a file.
- The local explorer compares two Team registrations head to head. Games takes an opponent ID beside the Team ID and shows meetings, scored and unscored counts, and wins, losses, draws and goals from the reported scores. A game's page links to the comparison.
- A Member link reads each Team from the league once per fetch instead of twice. If the league stops answering after the check for a next Session, the calendar uses the Teams that check already read instead of returning 503. The next fetch still reads every Team afresh.

## 2026-12-17

- Session and Member links now wait to announce the end of a Team's Session when the league lists a future kickoff without a field or opponent. The game appears once the league supplies both.

## 2026-12-15

- Schedules and calendars now use the division's game length. A 35-minute game ends 35 minutes after kickoff. When the league cannot supply a length, the game still appears with a 45-minute duration.

## 2026-12-14

- When the league asks for a pause with `Retry-After` on a 429 or 503 response, the backend waits up to ten minutes before its next league request. Calendar apps still get 503 and keep their last complete copy.
- Team searches and division browsing wait at most three seconds for a refresh. If the league times out or returns an error, the last Team list serves immediately for the next minute.
- When the league posts a final score, calendar titles show the chosen Team's goals first. Descriptions keep Home first. `GET /teams/{teamID}` includes the score and outcome for that Team.
- A daily check starts Deploy for missed auto-merges. Weekly and manual Security runs flag newer stable Go patches for the pinned minor.
- The league outage alarm now also emails Craig when the backend returns HTTP 500.
- Session links, Member links and downloads return 503 if the league omits the same required key from every game row for a Team. This keeps calendar apps from deleting games.

## 2026-12-13

- The local explorer skips unrelated games when a Team, Session, division or year filter matches only a few games. Results keep their order across pages.

## 2026-12-08

- Make production Session links on `https://craigdevjohnson.com/soccer/link/` instead of `next.craigdevjohnson.com`, which is going away. Links handed out before this keep the old address.

## 2026-12-01

- Share snapshot evidence checks across the Boise explorer, coverage report and archive publisher. Explorer Coverage distinguishes failed checks from oversized files and shows the dated archive-wide verdict.

## 2026-11-25

- Add the Boise collector, verified archive import and private AWS refresh worker. Collection and the daily schedule start disabled.
- Fix explorer startup on SQLite builds without extension loading and include games with missing registration details in team filters.
- Preserve queued daily refreshes and accepted observations during job recovery and retirement. Deploy routine archive changes through dev and production using the reviewed image digest.

## 2026-11-17

- Let the steps that run from a computer run in a cloud thread instead, with a device-code sign-in Craig approves on his phone.

## 2026-11-12

- Add this changelog, the agent docs in `docs/agents/` and the triage labels.

## 2026-11-11

- Hold GitHub Actions updates from Dependabot for Craig's review (#24).
- Add the plan for the soccer archive migration and Lobby operations (#23).

## 2026-11-10

- Auto-merge Dependabot's minor and patch updates once the required checks pass (#22).

## 2026-11-05

- Answer the chosen games as Google Calendar event bodies on `POST /events` (#21).
- Serve the calendar behind a Member link that follows each Team into its next Session (#20).

## 2026-11-04

- Check dependencies weekly, the OpenTofu providers too, with a seven-day cooldown (#16).
- Add issue forms, a pull request template, and the contributor, security and agent guides (#15).

## 2026-10-29

- Keep the event description in the league's Home vs Away order (#12).

## 2026-10-27

- Put the person's Team first in every game title and end it with the field (#11).

## 2026-10-16

- Pin the deploy roles to the function role, their state prefix and log groups (#10).

## 2026-10-14

- Deploy the backend from GitHub Actions: dev on a merge to `main`, production after Craig's approval (#8).

## 2026-10-13

- Hand Session links on to the next Session, and find every Team (#7).

## 2026-10-12

- Rename the Schedule Downloader to Let's Plan Soccer (#6).

## 2026-10-11

- Deploy one backend per site environment with `task infra:* ENV=<env>` (#5).
- Add the OpenTofu for the Lambda and its Function URL, CI and the deploy runbook (#3).

## 2026-10-10

- Add the backend for the Visitor flow: Team search by name and division, Session links and the calendar download (#1).
