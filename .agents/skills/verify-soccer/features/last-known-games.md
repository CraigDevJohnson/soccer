# Last known games

While the league's schedule service is down, a person can still see when a Team plays next: the games the archive last saw, with the date they were checked. Nothing that fills a calendar ever uses them.

## Sub-features

- `known-shown` answers a Team's coming games, marked with `last_known.checked_at`, when the league fails.
- `known-asked-only` keeps the plain 503 for a request that does not ask for them.
- `known-league-first` answers from the league, unmarked, when the league answers.
- `known-too-old` offers nothing when the division was last checked more than seven days ago.
- `known-missing` offers nothing when the file cannot be read, and logs it.
- `known-no-calendar` keeps downloads, Session links, Member links and Google events at 503.

## How to get to it (user POV)

- Open a Team on Let's Plan Soccer while the league is down. The site calls `GET /teams/{teamID}?last_known=true`.

## Driving it with verify

Preconditions:

- A run is live and `.agents/skills/verify-soccer/scripts/verify doctor` ends with `worth driving`.
- The stand-in is as seeded. Run `.agents/skills/verify-soccer/scripts/verify league reset`.

- **The league answers.** Run `.agents/skills/verify-soccer/scripts/verify league archive 2`, then `.agents/skills/verify-soccer/scripts/verify request GET '/teams/123456?last_known=true' --as known-live`. Check it with `.agents/skills/verify-soccer/scripts/verify expect known-live --status 200 --contains 9100001 --not-contains last_known --asked /teams/123456`.
- **Make a link while the league answers.** Run `.agents/skills/verify-soccer/scripts/verify request POST /links --as known-link --json '{"team_ids":["123456"]}'`.
- **The league fails.** Run `.agents/skills/verify-soccer/scripts/verify league fail /teams/123456`, then `.agents/skills/verify-soccer/scripts/verify request GET '/teams/123456?last_known=true' --as known-down`. The coming games are there and the played ones are not. Check it with `.agents/skills/verify-soccer/scripts/verify expect known-down --status 200 --contains '"last_known":{"checked_at":' --json 'games[id=9100003].remaining=true' --json 'games[id=9100004].field=1' --json-len games=3 --not-contains 9100001 --logged league_unavailable`.
- **Nobody asked for them.** Run `.agents/skills/verify-soccer/scripts/verify request GET /teams/123456 --as known-plain`. Check it with `.agents/skills/verify-soccer/scripts/verify expect known-plain --status 503 --json code=league_unavailable --not-contains last_known`.
- **Control.** Run `.agents/skills/verify-soccer/scripts/verify expect known-plain --control --status 200 --contains last_known`. It exits 0 because both checks fail.
- **No calendar gets them.** With the league still failing, run each of these, then check each answer with `.agents/skills/verify-soccer/scripts/verify expect NAME --status 503 --not-contains 9100003`.
  - `.agents/skills/verify-soccer/scripts/verify request POST '/calendar?last_known=true' --as known-file --json '{"team_ids":["123456"]}'`
  - `.agents/skills/verify-soccer/scripts/verify request POST '/links?last_known=true' --as known-new-link --json '{"team_ids":["123456"]}'`
  - `.agents/skills/verify-soccer/scripts/verify request GET '/links/{known-link.token}.ics?last_known=true' --as known-fetch`
  - `.agents/skills/verify-soccer/scripts/verify request POST '/feeds?last_known=true' --as known-feed --json '{"teams":[["123456"]]}'`
  - `.agents/skills/verify-soccer/scripts/verify request POST '/events?last_known=true' --as known-events --json '{"team_ids":["123456"]}'`
- **Too old.** Run `.agents/skills/verify-soccer/scripts/verify league archive 8`, then `.agents/skills/verify-soccer/scripts/verify request GET '/teams/123456?last_known=true' --as known-old`. Check it with `.agents/skills/verify-soccer/scripts/verify expect known-old --status 503 --json code=league_unavailable --not-logged last_known_unavailable`.
- **No file.** Run `.agents/skills/verify-soccer/scripts/verify league reset`, `.agents/skills/verify-soccer/scripts/verify league fail /teams/123456`, then `.agents/skills/verify-soccer/scripts/verify request GET '/teams/123456?last_known=true' --as known-none`. Check it with `.agents/skills/verify-soccer/scripts/verify expect known-none --status 503 --json code=league_unavailable --logged last_known_unavailable`.
- **Proof.** Run `.agents/skills/verify-soccer/scripts/verify league heal`, then `.agents/skills/verify-soccer/scripts/verify promises`. Every line is `PASS`.

## Gotchas

- `league reset` takes the archive's file away again. It also starts a new recipe, so check an answer before the reset that follows it.
- Reads of the archive's file are not league requests and are not in `league.log`.
- Not driven here: a league that hangs, S3's permissions and the worker that writes the file. `go test ./internal/api/` and `task collector:test` hold the first and the last.
