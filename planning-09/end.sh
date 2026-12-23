#!/usr/bin/env bash
# Test of planning piece 09, the end: reads every runner that the test registered, one by one, by its number.
# It lists nothing. The answer 404 means that the runner is gone.
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/planning-09/lib.sh"
prepare_machine
mint_token || exit 1
unset APP_KEY
gone=0; there=0
for id in $(tr -s ' \n' ' ' < "$SRC/planning-09/trigger/end"); do
  gh_api GET "/orgs/$ORG/actions/runners/$id"
  if [ "$LAST_CODE" = 404 ]; then gone=$((gone+1)); say "END runner id=$id status_of_a_read=404"
  else
    there=$((there+1))
    say "END runner id=$id status_of_a_read=$LAST_CODE name_starts_with_planning_09=$(jq -r 'if (.name // "" | startswith("planning-09-")) then "yes" else "no" end' "$STATE/last.json") status=$(jq -r '.status // "-"' "$STATE/last.json")"
  fi
done
say "END read=$((gone+there)) gone=$gone still_there=$there"
