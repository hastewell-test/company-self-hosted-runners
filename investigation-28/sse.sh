#!/usr/bin/env bash
# S13-T10: a job is assigned to a scale set, and the program starts no runner for it on purpose.
# Case A: after a wait, a classic runner with the same label comes. Case B: after a wait, a second scale set with the same label comes.
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/investigation-28/lib.sh"
RUN="$1"
S="${NAME_PREFIX}t10-$RUN"; S2="${NAME_PREFIX}t10-second-$RUN"
prepare_machine
mint_token || exit 1
SSKEY="$APP_KEY"; unset APP_KEY
install_runner_dist || exit 1
build_ssctl "$SRC" || exit 1
start_gate_runner "$RUN" t10 || exit 1
mark() { say "PHASE $*"; echo "$(ts) ---- PHASE $* ----" >> "$STATE/ss-s.log"; }
ss_start s --name "$S" --max 2 --keep --runner-prefix "${NAME_PREFIX}t10-r-$RUN-"
ss_wait s "SESSION ok" 1 120
ss_ctl s start none
sleep 5

mark "A: the program sends a maximum of 2 and starts no runner, then one job is queued"
open_gate 1
sleep 180
say "RESULT T10 case A after 180 s without a runner: $(jobs_state '^pa$')"
mark "A2: a classic runner with the same label starts"
d=$(new_runner_dir other)
register_classic "$d" "${NAME_PREFIX}t10-other-$RUN" "$S" "$GROUP_NAME_PUBLIC" && start_runner "$d" other
wait_log other "Listening for Jobs" 60
sleep 90
say "RESULT T10 case A 90 s after a classic runner with the same label listens: $(jobs_state '^pa$')"
list_runners CASE-A
stop_runner other
remove_my_runners "t10-other-$RUN"
if ! jobs_state '^pa$' | grep -q '=completed/'; then
  mark "A3: the program starts runners again"
  ss_ctl s start all
  wait_jobs '^pa$' 1 300
  say "RESULT T10 case A after the program starts runners again: $(jobs_state '^pa$')"
  ss_ctl s start none
  sleep 10
fi

mark "B: again the program starts no runner, then one job is queued"
open_gate 2
sleep 90
say "RESULT T10 case B after 90 s without a runner: $(jobs_state '^pb$')"
mark "B2: a second scale set with the same label starts, maximum 1"
ss_start t --name "$S2" --labels "$S" --max 1 --runner-prefix "${NAME_PREFIX}t10-second-r-$RUN-"
ss_wait t "SESSION ok" 1 120
sleep 120
say "RESULT T10 case B 120 s after a second scale set with the same label listens: $(jobs_state '^pb$')"
if ! jobs_state '^pb$' | grep -q '=completed/'; then
  mark "B3: the first program starts runners again"
  ss_ctl s start all
  wait_jobs '^pb$' 1 300
  say "RESULT T10 case B after the first program starts runners again: $(jobs_state '^pb$')"
fi
ss --mode list --name before-stop
ss_stop s; ss_stop t
stop_runner gate
ss_show s; ss_show t
show_log other
show_all_runner_logs
sudo pkill -KILL -u "$INNER_USER" 2>/dev/null; sleep 2
ss --mode delete --name cleanup --delete-prefix "$S"
ss --mode delete --name cleanup2 --delete-prefix "$S2"
remove_my_runners "$RUN"
ss --mode list --name after
list_runners END
