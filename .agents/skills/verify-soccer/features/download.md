# Choose games and download

A person keeps the remaining games ticked, or changes the ticks, and downloads the chosen games as an .ics file. A Member can ask for the same games as Google Calendar event bodies, which the site writes into their Google calendar.

## Sub-features

- `download-default` ticks every remaining game and no played one.
- `download-choice` leaves out `excluded` games and adds `included` played games.
- `download-since` judges the default from `since`, the moment the person read the schedule, and not from the moment of the request.
- `download-event` writes each game as a 45-minute event in Mountain time, titled with the person's Team first, then its opponent, then the field; the description gives the field and the game as the league lists it, Home vs Away.
- `download-two-teams` keeps the league's Home vs Away order for a game between two chosen Teams, and names the file and the calendar after both.
- `download-google` answers the same games as Google Calendar event bodies from `POST /events`.
- `download-no-notice` never adds the end-of-Session notice to a download.
- `download-whole-or-nothing` answers 503 when the league fails for any one Team.
- `download-bad-body` refuses a body with unknown fields (400) and a body over 64 KiB (413).

## How to get to it (user POV)

- On the site's Let's Plan Soccer page, with Teams chosen and games ticked, press download. The site calls `POST /calendar`.
- As a signed-in Member with access, press Add to write the games into a Google calendar. The site calls `POST /events` with the same body and does all the Google work itself.

The page and the Google access belong to The Lobby and are not driven here.

## Driving it with verify

Preconditions:

- A run is live and `.agents/skills/verify-soccer/scripts/verify doctor` ends with `worth driving`.
- The stand-in is as seeded. Run `.agents/skills/verify-soccer/scripts/verify league reset`.

- **See the games.** Read the schedule the person ticks from. Run `.agents/skills/verify-soccer/scripts/verify request GET /teams/123456 --as picked`. Its `as_of` is the moment the ticks are judged from.
- **Default download.** Download without changing a tick. Run `.agents/skills/verify-soccer/scripts/verify request POST /calendar --as file --json '{"team_ids":["123456"],"since":"{picked.as_of}"}'`. The answer is a file named `ROVERS.ics` with the three remaining games, each titled with ROVERS first. Check it with `.agents/skills/verify-soccer/scripts/verify expect file --status 200 --header 'Content-Type=text/calendar; charset=utf-8' --header 'Content-Disposition=attachment; filename="ROVERS.ics"' --contains 'X-WR-CALNAME:ROVERS' --event-count 3 --game '9100003=ROVERS vs KICKERS - Field 3' --game '9100004=ROVERS vs BANDITS - Field 1' --game '77=ROVERS vs BANDITS - North Court' --no-game 9100001 --no-game 9100002`.
- **Event details.** Read one event of that file. Run `.agents/skills/verify-soccer/scripts/verify expect file --contains 'DTSTART;TZID=America/Denver:{seed.g9100003_start}' --contains 'DTEND;TZID=America/Denver:{seed.g9100003_end}' --contains 'DESCRIPTION:Field 3\nKICKERS vs ROVERS\n' --contains 'TRIGGER:-PT40M'`. The event runs 45 minutes in Mountain time, its description keeps the league's Home vs Away order, and it has a 40-minute reminder.
- **Changed ticks.** Untick one remaining game and tick one played game. Run `.agents/skills/verify-soccer/scripts/verify request POST /calendar --as chosen --json '{"team_ids":["123456"],"excluded":["9100004"],"included":["9100001"],"since":"{picked.as_of}"}'`. The file holds the played game and not the unticked one. Check it with `.agents/skills/verify-soccer/scripts/verify expect chosen --status 200 --event-count 3 --game '9100001=ROVERS vs KICKERS - Field 3' --game 9100003 --game 77 --no-game 9100004`.
- **Control.** Show that the Changed ticks check can fail: run its two telling checks on `file`, the download made without changing a tick. Run `.agents/skills/verify-soccer/scripts/verify expect file --control --game '9100001=ROVERS vs KICKERS - Field 3' --no-game 9100004`. With `--control` every check given must fail, and the command exits 0 when both do. It prints `EXPECTED FAIL has game 9100001 titled 'ROVERS vs KICKERS - Field 3' (got [])` and `EXPECTED FAIL has no game 9100004 (found 'ROVERS vs BANDITS - Field 1')`: nobody ticked the played game or unticked the other. If it exits 1, a check passed without the change and proves nothing; stop and repair the recipe.
- **An older since.** Download with the moment the person read the schedule a week back, when `9100002` was still to come. Run `.agents/skills/verify-soccer/scripts/verify request POST /calendar --as file-since --json '{"team_ids":["123456"],"since":"{seed.g9100002_start_rfc3339}"}'`. The game that started at that moment is in, and the one before it is not. Check it with `.agents/skills/verify-soccer/scripts/verify expect file-since --status 200 --event-count 4 --game 9100002 --game 9100003 --game 9100004 --game 77 --no-game 9100001`. Show that it can fail, on the download from now: `.agents/skills/verify-soccer/scripts/verify expect file --control --event-count 4 --game 9100002`.
- **Two Teams.** Download for ROVERS and KICKERS together. Run `.agents/skills/verify-soccer/scripts/verify request POST /calendar --as both --json '{"team_ids":["123456","654321"]}'`. The game between them appears once, in the league's Home vs Away order. Check it with `.agents/skills/verify-soccer/scripts/verify expect both --status 200 --header 'Content-Disposition=attachment; filename="ROVERS_KICKERS.ics"' --contains 'X-WR-CALNAME:ROVERS + KICKERS' --event-count 4 --game '9100003=KICKERS vs ROVERS - Field 3' --game '9100006=KICKERS vs BANDITS - Field 2'`.
- **Google Calendar events.** Ask for the default choice as event bodies. Run `.agents/skills/verify-soccer/scripts/verify request POST /events --as google --json '{"team_ids":["123456"],"since":"{picked.as_of}"}'`. Three event bodies come back. Check them with `.agents/skills/verify-soccer/scripts/verify expect google --status 200 --json-len events=3 --json 'events.0.id="9100003"' --json 'events.0.summary=ROVERS vs KICKERS - Field 3' --json events.0.status=confirmed --json 'events.0.start.dateTime={seed.g9100003_start_rfc3339}' --json 'events.0.end.dateTime={seed.g9100003_end_rfc3339}' --json events.0.start.timeZone=America/Denver --json events.0.reminders.overrides.0.method=popup --json events.0.reminders.overrides.0.minutes=40 --json events.0.extendedProperties.private.game_id=9100003 --json events.2.id=lps6srg --json events.2.extendedProperties.private.game_id=77`. The league's game ID is the event ID, and the short game ID `77` becomes `lps6srg`.
- **No notice in a download.** Download for OWLS, whose Session is over. Run `.agents/skills/verify-soccer/scripts/verify request POST /calendar --as over-file --json '{"team_ids":["135790"]}'`. The file is empty: no game remains, and a download gets no notice. Check it with `.agents/skills/verify-soccer/scripts/verify expect over-file --status 200 --event-count 0 --no-event 'OWLS: this Session is over'`.
- **League fails for one Team.** Make the league fail for KICKERS. Run `.agents/skills/verify-soccer/scripts/verify league fail /teams/654321`, then `.agents/skills/verify-soccer/scripts/verify request POST /calendar --as file-partial --json '{"team_ids":["123456","654321"]}'` and `.agents/skills/verify-soccer/scripts/verify request POST /events --as file-partial-google --json '{"team_ids":["123456","654321"]}'`. Both refuse rather than leave KICKERS out. Check them with `.agents/skills/verify-soccer/scripts/verify expect file-partial --status 503 --json code=league_unavailable --logged league_unavailable` and `.agents/skills/verify-soccer/scripts/verify expect file-partial-google --status 503 --json code=league_unavailable --logged league_unavailable`. Put the league back with `.agents/skills/verify-soccer/scripts/verify league heal`.
- **Unknown Team.** Download for a Team ID the league does not know. Run `.agents/skills/verify-soccer/scripts/verify request POST /calendar --as file-unknown --json '{"team_ids":["999999"]}'`. Check it with `.agents/skills/verify-soccer/scripts/verify expect file-unknown --status 404 --json code=team_not_found`.
- **Bad body.** Send a body with an unknown field, then one over the size limit. Run `.agents/skills/verify-soccer/scripts/verify request POST /calendar --as bad-body --json '{"teams":["123456"]}'` and `.agents/skills/verify-soccer/scripts/verify request POST /calendar --as too-large --body-size 70000`. Check them with `.agents/skills/verify-soccer/scripts/verify expect bad-body --status 400 --json code=bad_request --league-requests 0` and `.agents/skills/verify-soccer/scripts/verify expect too-large --status 413 --json code=too_large --league-requests 0`.
- **Proof.** Run `.agents/skills/verify-soccer/scripts/verify promises`. Every line is `PASS`. The step files of `file`, `chosen` and `both` hold each .ics as sent.

## Gotchas

- The title puts the person's Team first only when one chosen Team plays in the game. With both sides chosen, the league's Home vs Away order stays. ROVERS and KICKERS meet twice, so check titles by game ID.
- The site tells a moved game by `DTSTART;TZID=America/Denver:…` and the first line of the description. The `Event details` step checks both forms. A change to either would read as every game moving.
- Calendar lines fold at 75 octets. `expect` unfolds them before matching; the `.body` file is as sent.
- Without `since`, the default is judged at the moment of the request.
- Not driven here: a `since` later than now, which is read as now, and a game that starts in the very second of `since` or of the request. The seed has no game that close. Nothing here covers either.
- `--body-size` sends filler in the shape of a choice. It proves the size limit, not the parsing of a large real choice.
- `--control` turns `expect` round: the `Control` step exits 0 because its checks fail. Give it only checks that tell the two answers apart. `--event-count 3` is not one: both files hold three events.
