#!/usr/bin/env bash
# S13-T10, the long watch: a job is assigned to a scale set, and the program starts no runner for it on purpose.
# Another taker with the same label listens for seven minutes. The trigger file says which one: "classic" or "set".
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/investigation-28/lib.sh"
RUN="$1"
CASE="$(head -n 1 "$SRC/investigation-28/trigger/ssf")"
S="${NAME_PREFIX}t10l-$RUN"; S2="${NAME_PREFIX}t10l-second-$RUN"
prepare_machine
mint_token || exit 1
SSKEY="$APP_KEY"; unset APP_KEY
install_runner_dist || exit 1
build_ssctl "$SRC" || exit 1
start_gate_runner "$RUN" t10l || exit 1
mark() { say "PHASE $*"; echo "$(ts) ---- PHASE $* ----" >> "$STATE/ss-s.log"; }
say "T10 long watch, the other taker is: $CASE"
ss_start s --name "$S" --max 2 --keep --runner-prefix "${NAME_PREFIX}t10l-r-$RUN-"
ss_wait s "SESSION ok" 1 120
ss_ctl s start none
sleep 5
mark "1: the program sends a maximum of 2 and starts no runner, then one job is queued"
open_gate 1
ss_wait s "JobAssigned" 1 180
sleep 15
say "RESULT T10 long, 15 s after the job was assigned to the first set: $(jobs_state '^pa$')"
mark "2: the other taker with the same label starts ($CASE)"
if [ "$CASE" = "set" ]; then
  ss_start t --name "$S2" --labels "$S" --max 1 --runner-prefix "${NAME_PREFIX}t10l-second-r-$RUN-"
  ss_wait t "SESSION ok" 1 120
else
  d=$(new_runner_dir other)
  register_classic "$d" "${NAME_PREFIX}t10l-other-$RUN" "$S" "$GROUP_NAME_PUBLIC" && start_runner "$d" other
  wait_log other "Listening for Jobs" 60
fi
for i in $(seq 1 14); do
  sleep 30
  say "RESULT T10 long, $((i*30)) s after the other taker listens: $(jobs_state '^pa$')"
  jobs_state '^pa$' | grep -q '=completed/' && break
done
list_runners WATCH-END
ss --mode list --name watch-end
mark "3: the other taker stops, the first program starts runners again, and a last job is queued"
if [ "$CASE" = "set" ]; then ss_stop t; else stop_runner other; remove_my_runners "t10l-other-$RUN"; fi
ss_ctl s start all
wait_jobs '^pa$' 1 300
say "RESULT T10 long, at the end: $(jobs_state '^pa$')"
open_gate 2
wait_jobs '^pb$' 1 300
say "RESULT T10 long, the last job: $(jobs_state '^pb$')"
ss_stop s
stop_runner gate
ss_show s; [ "$CASE" = "set" ] && ss_show t
[ "$CASE" = "set" ] || show_log other
show_all_runner_logs
sudo pkill -KILL -u "$INNER_USER" 2>/dev/null; sleep 2
ss --mode delete --name cleanup --delete-prefix "$S"
ss --mode delete --name cleanup2 --delete-prefix "$S2"
remove_my_runners "$RUN"
ss --mode list --name after
list_runners END
