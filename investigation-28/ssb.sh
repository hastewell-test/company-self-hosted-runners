#!/usr/bin/env bash
# S12-T3: a scale set and one classic runner carry the same label. Single jobs, one after the other.
# Phase a: the scale set starts a runner only when a job is assigned. Phase b: the scale set keeps one idle runner ready.
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/investigation-28/lib.sh"
RUN="$1"
LA="${NAME_PREFIX}t3-a-$RUN"; LB="${NAME_PREFIX}t3-b-$RUN"
prepare_machine
mint_token || exit 1
SSKEY="$APP_KEY"; unset APP_KEY
install_runner_dist || exit 1
build_ssctl "$SRC" || exit 1
start_gate_runner "$RUN" t3 || exit 1
# the order of the registrations comes from the trigger file: "classic-first" or "set-first"
ORDER="$(head -n 1 "$SRC/investigation-28/trigger/ssb")"
say "T3 order of the registrations: $ORDER"
classic_part() {
  da=$(new_runner_dir ca); register_classic "$da" "${NAME_PREFIX}t3-classic-a-$RUN" "$LA" "$GROUP_NAME_PUBLIC" || exit 1; start_runner "$da" ca
  db=$(new_runner_dir cb); register_classic "$db" "${NAME_PREFIX}t3-classic-b-$RUN" "$LB" "$GROUP_NAME_PUBLIC" || exit 1; start_runner "$db" cb
}
set_part() {
  ss_start a --name "${NAME_PREFIX}t3-set-a-$RUN" --labels "$LA" --max 2 --min 0 --runner-prefix "${NAME_PREFIX}t3-set-a-r-$RUN-"
  ss_start b --name "${NAME_PREFIX}t3-set-b-$RUN" --labels "$LB" --max 2 --min 1 --runner-prefix "${NAME_PREFIX}t3-set-b-r-$RUN-"
}
if [ "$ORDER" = "set-first" ]; then
  set_part; ss_wait a "SESSION ok" 1 120; ss_wait b "SESSION ok" 1 120; sleep 15; classic_part
else
  classic_part; set_part
fi
wait_log ca "Listening for Jobs" 120; wait_log cb "Listening for Jobs" 120
ss_wait a "SESSION ok" 1 120; ss_wait b "START-RUNNER" 1 120
sleep 20
list_runners READY
open_gate 1
wait_jobs '^(a|b) \(' 16 900
say "RESULT T3 where each job went:"
jobs_state '^(a|b) \(' | tr ' ' '\n' | sed 's/^/  /'
say "RESULT T3 phase a (set starts runners on demand): classic=$(jobs_state '^a \(' | tr ' ' '\n' | grep -c 'classic') scale_set=$(jobs_state '^a \(' | tr ' ' '\n' | grep -c 'set-a-r')"
say "RESULT T3 phase b (set keeps one idle runner): classic=$(jobs_state '^b \(' | tr ' ' '\n' | grep -c 'classic') scale_set=$(jobs_state '^b \(' | tr ' ' '\n' | grep -c 'set-b-r')"
ss_stop a; ss_stop b
stop_runner ca; stop_runner cb; stop_runner gate
ss_show a; ss_show b
show_log ca; show_log cb
show_all_runner_logs
sudo pkill -KILL -u "$INNER_USER" 2>/dev/null; sleep 2
remove_my_runners "$RUN"
ss --mode list --name after
list_runners END
