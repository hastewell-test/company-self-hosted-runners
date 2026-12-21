#!/usr/bin/env bash
# The end: remove every runner and every scale set of these tests that is still registered, then read the lists again.
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/investigation-28/lib.sh"
prepare_machine
mint_token || exit 1
SSKEY="$APP_KEY"; unset APP_KEY
build_ssctl "$SRC" || exit 1
list_runners BEFORE-CLEANUP
ss --mode list --name before-cleanup
remove_my_runners ""
ss --mode delete --name cleanup --delete-prefix "$NAME_PREFIX"
sleep 5
list_runners FINAL
ss --mode list --name final
ss --mode list --name final-default-group --group Default
gh_api GET "/orgs/$ORG/actions/runner-groups?per_page=100"
say "FINAL runner groups status=$LAST_CODE: $(jq -c '[.runner_groups[] | {id, name, allows_public_repositories, default}]' "$STATE/last.json")"
gh_api GET "/orgs/$ORG/actions/runner-groups/1/runners?per_page=100"; say "FINAL runners in group 1: status=$LAST_CODE total_count=$(jq -r .total_count "$STATE/last.json")"
gh_api GET "/orgs/$ORG/actions/runner-groups/3/runners?per_page=100"; say "FINAL runners in group 3: status=$LAST_CODE total_count=$(jq -r .total_count "$STATE/last.json")"
