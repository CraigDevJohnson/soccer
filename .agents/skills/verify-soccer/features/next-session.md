# The next Session

A Team ID belongs to one Session, so a Session link stops getting games when its Session ends. The backend finds the Team that carries a Team on into the next Session, or the Teams for the person to choose from. It compares coaches and never names one.

## Sub-features

- `next-follow` answers `follow` when exactly one Team of the next Session has the same name and the same coach.
- `next-ask` answers `ask` with every same-name Team of the next Session, each marked `same_coach` or not, same coach first; also when there is one and its coach is another.
- `next-none` answers `none` when no Team has the name yet, with the same coach's Teams under other names in `similar`.
- `next-one-day` leaves out Teams of a one-day event, such as a Saturday tournament.
- `next-coach-private` never puts a coach id in an answer or a log line.
- `next-errors` answers `invalid_team_id`, `team_not_found` and `league_unavailable`.

## How to get to it (user POV)

- Open the link in an end-of-Session notice. It leads to the site's Let's Plan Soccer page with every Team ID of the link as `after`, and the site calls `GET /teams/{teamID}/next` for each.

A Member link asks the same question by itself on every fetch; see [Member link](./member-link.md). The page belongs to The Lobby and is not driven here.

## Driving it with verify

Preconditions:

- A run is live and `.agents/skills/verify-soccer/scripts/verify doctor` ends with `worth driving`.
- The stand-in is as seeded. Run `.agents/skills/verify-soccer/scripts/verify league reset`.

- **One clear match.** Ask for the next Session of ROVERS. Run `.agents/skills/verify-soccer/scripts/verify request GET /teams/123456/next --as follow`. The answer is `follow` with the one ROVERS of Session 174 that has the same coach; the ROVERS of the Saturday Cup is left out. Check it with `.agents/skills/verify-soccer/scripts/verify expect follow --status 200 --json match=follow --json team.id=123456 --json-len teams=1 --json 'teams.0.id="223344"' --json 'teams.0.season="174"' --json teams.0.same_coach=true --json-len similar=0 --not-contains 223399`.
- **Several to choose from.** Ask for the next Session of BANDITS. Run `.agents/skills/verify-soccer/scripts/verify request GET /teams/111222/next --as ask`. The answer is `ask` with two Teams, the one with the same coach first. Check it with `.agents/skills/verify-soccer/scripts/verify expect ask --status 200 --json match=ask --json-len teams=2 --json teams.0.id=311222 --json teams.0.same_coach=true --json teams.1.id=311221 --json teams.1.same_coach=false --json-len similar=0`. By division and by Team ID the other one would come first.
- **One Team, another coach.** Ask for the next Session of HERONS. Run `.agents/skills/verify-soccer/scripts/verify request GET /teams/135791/next --as ask-one`. One Team of Session 174 is named HERONS, but it has another coach, so the answer is `ask` and not `follow`. Check it with `.agents/skills/verify-soccer/scripts/verify expect ask-one --status 200 --json match=ask --json-len teams=1 --json teams.0.id=335791 --json teams.0.same_coach=false --json-len similar=0`.
- **Control.** Show that the `follow` check can fail: run its three telling checks on `ask`, the answer for a Team with two Teams to choose from. Run `.agents/skills/verify-soccer/scripts/verify expect ask --control --json match=follow --json-len teams=1 --json teams.0.id=223344`. With `--control` every check given must fail, and the command exits 0 when all three do. It prints `EXPECTED FAIL match is follow (got "ask")`, `EXPECTED FAIL teams.0.id is 223344 (got "311222")` and `EXPECTED FAIL teams has 1 entries (got 2)`. If it exits 1, a check passed on the wrong answer and proves nothing; stop and repair the recipe.
- **None yet.** Ask for the next Session of OWLS. Run `.agents/skills/verify-soccer/scripts/verify request GET /teams/135790/next --as none`. No Team of Session 174 is named OWLS, and the same coach's Team under another name is offered as similar. Check it with `.agents/skills/verify-soccer/scripts/verify expect none --status 200 --json match=none --json-len teams=0 --json-len similar=1 --json similar.0.id=335790 --json 'similar.0.name=NIGHT OWLS'`.
- **Nothing later.** Ask for the next Session of a Team of the latest Session. Run `.agents/skills/verify-soccer/scripts/verify request GET /teams/223344/next --as latest`. Check it with `.agents/skills/verify-soccer/scripts/verify expect latest --status 200 --json match=none --json-len teams=0 --json-len similar=0`.
- **Errors.** Ask with a Team ID that is not six digits, then with one the league does not know. Run `.agents/skills/verify-soccer/scripts/verify request GET /teams/12/next --as next-bad-id` and `.agents/skills/verify-soccer/scripts/verify request GET /teams/999999/next --as next-unknown`. Check them with `.agents/skills/verify-soccer/scripts/verify expect next-bad-id --status 400 --json code=invalid_team_id --league-requests 0` and `.agents/skills/verify-soccer/scripts/verify expect next-unknown --status 404 --json code=team_not_found`.
- **League down.** Make the league fail for ROVERS and ask again. Run `.agents/skills/verify-soccer/scripts/verify league fail /teams/123456`, then `.agents/skills/verify-soccer/scripts/verify request GET /teams/123456/next --as next-down`. Check it with `.agents/skills/verify-soccer/scripts/verify expect next-down --status 503 --json code=league_unavailable --logged league_unavailable`. Put the league back with `.agents/skills/verify-soccer/scripts/verify league heal`.
- **Proof.** Check that no coach is named. Run `.agents/skills/verify-soccer/scripts/verify promises`. Every line is `PASS`, the two about coach ids included: the seed's coach ids are in no answer and no log line. `same_coach` is the only word about a coach in an answer.

## Gotchas

- `follow` has one candidate because the Saturday Cup is a one-day event. If the seed's division `210090` stops starting and ending on one day, the answer becomes `ask`.
- The finder reads the Team list and each division's facts, which the backend keeps in memory. `--asked /teams/search_teams` or `--asked /division_seasons/210046` holds only on first use after a launch or a `restart`.
- An unknown Team ID answers 404 here, and a Team with no Session number answers `none`. Neither is an outage.
- `--control` turns `expect` round: the `Control` step exits 0 because its checks fail. Give it only checks that tell the two answers apart. `teams.0.same_coach=true` is not one: it holds for `follow` and for `ask`.
- Not seeded, so not driven: a coach id with more than three Teams in one Session, the league's own club Teams, of which none is offered; a Session after the next one; a name in other letters or with spaces; a Team with no coach or no Session. `go test ./internal/next/` holds them.
