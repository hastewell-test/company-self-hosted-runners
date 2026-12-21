#!/usr/bin/env bash
# S13-T6: change the labels and the group of a busy classic runner, and start a kept runner with --once.
set -u
. "$(dirname "$0")/lib.sh"
RUN="$1"
K="${NAME_PREFIX}t6-kept-$RUN"
LA="${NAME_PREFIX}t6-a-$RUN"; LB="${NAME_PREFIX}t6-b-$RUN"; LC="${NAME_PREFIX}t6-c-$RUN"
prepare_machine
mint_token || exit 1
unset APP_KEY
install_runner_dist || exit 1
dk=$(new_runner_dir k)
register_classic "$dk" "$K" "$LA" "$GROUP_NAME_PUBLIC" || exit 1
ID=$(runner_id_by_name "$K"); say "RUNNER id=$ID"
show() { gh_api GET "/orgs/$ORG/actions/runners/$ID"; say "$1 status=$LAST_CODE $(jq -c '{status,busy,runner_group_id,labels:[.labels[]|.name]}' "$STATE/last.json" 2>/dev/null)"; }
set_labels() { gh_api PUT "/orgs/$ORG/actions/runners/$ID/labels" "{\"labels\":[\"$1\"]}"; say "SET labels=$1 status=$LAST_CODE $(jq -c '[.labels[]?|.name] // .message' "$STATE/last.json" 2>/dev/null)"; }
set_group() { gh_api PUT "/orgs/$ORG/actions/runner-groups/$1/runners/$ID"; say "SET group=$1 status=$LAST_CODE $(jq -r '.message // ""' "$STATE/last.json" 2>/dev/null)"; }
count() { grep -c -- "$1" "$STATE/k.log"; }
wait_count() { local end=$(( $(date +%s) + $3 )); until [ "$(count "$1")" -ge "$2" ]; do [ "$(date +%s)" -ge "$end" ] && { say "WAIT no $2 x \"$1\" after $3 s"; return 1; }; sleep 1; done; }
watch_quiet() { local n; n=$(count "Running job:"); sleep "$1"; [ "$(count "Running job:")" -eq "$n" ] && say "QUIET the runner took no job in $1 s ($2)" || say "NOT-QUIET the runner took a job within $1 s ($2)"; }

start_runner "$dk" k
# phase 1: labels. Two jobs want label A (45 s each), one job wants label B.
wait_count "Running job: p1" 1 180 || { show_log k; remove_my_runners "$RUN"; exit 1; }
show "P1 busy with the first job of label A"
set_labels "$LB"
show "P1 after the change of labels, while busy"
wait_count "completed with result" 1 120
wait_count "Running job: p1c-label-b" 1 60 && say "P1 the job for label B was taken after the busy job ended"
wait_count "completed with result" 2 60
watch_quiet 40 "labels are B, one job for label A waits"
show "P1 idle with label B"
t0=$(date +%s); set_labels "$LA"
wait_count "Running job: p1" 3 180 && say "P1 the waiting job for label A was taken $(( $(date +%s) - t0 )) s after the labels were set back"
# phase 2: group. While the second job of label A runs, the runner moves to the group Default, which does not allow public repositories.
show "P2 busy"
set_group "$GROUP_ID_DEFAULT"
show "P2 after the move to the group Default, while busy"
wait_count "completed with result" 3 120
watch_quiet 45 "group is Default, the job p2a for label A waits"
show "P2 idle in the group Default"
t0=$(date +%s); set_group "$GROUP_ID_PUBLIC"
wait_count "Running job: p2a" 1 180 && say "P2 the waiting job was taken $(( $(date +%s) - t0 )) s after the move back"
wait_count "completed with result" 4 60
# phase 3: --once. Two jobs wait for label C.
stop_runner k
cp "$STATE/k.log" "$STATE/k-part1.log"
show "P3 after the runner was stopped"
as_inner "$dk" ./run.sh --once > "$STATE/k.log" 2>&1 &
echo $! > "$STATE/k.pid"
sleep 8
set_labels "$LC"
wait_exit k 180
show "P3 after the runner with --once ended"
say "P3 files of the registration after --once: $(sudo ls -A "$dk" | grep -E '^\.(runner|credentials|credentials_rsaparams)$' | tr '\n' ' ')"
cp "$STATE/k.log" "$STATE/k-part2.log"
sleep 30
show "P3 30 s later, one job for label C still waits"
start_runner "$dk" k
wait_count "completed with result" 1 180
show "P3 after a normal start"
stop_runner k
for f in k-part1 k-part2 k; do show_log $f; done
remove_my_runners "$RUN"
list_runners END
