#!/usr/bin/env bash
# First thing: one classic ephemeral runner and one just-in-time runner, inside a job on a runner of GitHub.
# Each registers, takes one job and is removed.
set -u
. "$(dirname "$0")/lib.sh"
RUN="$1"
A="${NAME_PREFIX}first-classic-$RUN"
B="${NAME_PREFIX}first-jit-$RUN"

prepare_machine
mint_token || exit 1
unset APP_KEY
list_runners BEFORE || exit 1
gh_api GET "/orgs/$ORG/actions/runner-groups"
say "GROUPS status=$LAST_CODE $(jq -c '[.runner_groups[]? | {id,name,visibility,allows_public_repositories}]' "$STATE/last.json")"
install_runner_dist || exit 1

da=$(new_runner_dir a)
register_classic "$da" "$A" "$A" "$GROUP_NAME_PUBLIC" --ephemeral || exit 1
start_runner "$da" a
db=$(new_runner_dir b)
register_jit "$db" "$B" "[\"$B\"]" "$GROUP_ID_PUBLIC" || exit 1
start_runner "$db" b jit
sleep 15
list_runners REGISTERED

wait_exit a 420; ra=$?
wait_exit b 420; rb=$?
show_log a
show_log b
sleep 5
list_runners AFTER
remove_my_runners
list_runners END
[ $ra -eq 0 ] && [ $rb -eq 0 ] && say "RESULT first both runners took one job and ended" || { say "RESULT first not complete classic_wait=$ra jit_wait=$rb"; stop_runner a; stop_runner b; exit 1; }
