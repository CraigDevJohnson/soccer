#!/bin/sh
set -eu

verify=.agents/skills/verify-soccer/scripts/verify
VERIFY_SOCCER_RUN=$(python3 -c 'import secrets; print("session-link-" + secrets.token_hex(12))')
export VERIFY_SOCCER_RUN

finish() {
  result=$?
  if [ ! -d ".verify/$VERIFY_SOCCER_RUN" ]; then
    exit "$result"
  fi
  if [ "$started_requests" = yes ]; then
    "$verify" promises || result=1
  fi
  "$verify" cleanup || result=1
  "$verify" evidence || result=1
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    echo "run_id=$VERIFY_SOCCER_RUN" >> "$GITHUB_OUTPUT"
  fi
  exit "$result"
}

started_requests=no
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

"$verify" launch --run-id "$VERIFY_SOCCER_RUN"
"$verify" doctor
"$verify" league reset

started_requests=yes
"$verify" request GET '/schedule?team=123456&team=654321' --as link-seen
"$verify" request POST /links --as default-link \
  --json '{"team_ids":["123456","654321"],"since":"{link-seen.as_of}"}'
"$verify" request GET '/links/{default-link.token}.ics' --as default
"$verify" expect default --control --no-game 9100004 --event-count 3

"$verify" request POST /links --as link \
  --json '{"team_ids":["123456","654321"],"excluded":["9100004"],"since":"{link-seen.as_of}"}'
"$verify" expect link --status 201 --json-len teams=2 --json 'failed=[]' \
  --json 'teams.0.id="123456"' --json 'teams.0.season="173"'
"$verify" request GET '/links/{link.token}.ics' --as fetch --ua 'CalendarApp/1.0 (verify-soccer)'
"$verify" expect fetch --status 200 --event-count 3 --no-game 9100004 --no-game 9100001 \
  --header 'Content-Type=text/calendar; charset=utf-8' --header 'Cache-Control=private, max-age=900' \
  --contains 'X-WR-CALNAME:ROVERS + KICKERS' --league-requests 2 \
  --game '9100003=KICKERS vs ROVERS - Field 3' --game '9100006=KICKERS vs BANDITS - Field 2' \
  --game '77=ROVERS vs BANDITS - North Court' --asked /teams/123456 --asked /teams/654321 \
  --logged-field 'request.route=/links/{token}' --logged-field 'request.ua=CalendarApp/1.0 (verify-soccer)'

"$verify" request POST /links --as over-link --json '{"team_ids":["135790"]}'
"$verify" request GET '/links/{over-link.token}.ics' --as over
"$verify" expect over --status 200 --event-count 1 --event 'OWLS: this Session is over' \
  --contains 'DTSTART;VALUE=DATE:{seed.g9200002_next_date}' --contains 'TRANSP:TRANSPARENT' \
  --contains 'URL:https://lobby.invalid/soccer?after=135790'

"$verify" expect link --json 'url=https://lobby.invalid/soccer/link/{link.token}.ics'
