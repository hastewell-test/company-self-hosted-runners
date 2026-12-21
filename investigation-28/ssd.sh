#!/usr/bin/env bash
# S12-T5 with S13-T10: one scale set. More jobs than the maximum, a maximum of 0, a client that is stopped while jobs wait,
# and a job that the program leaves untaken on purpose.
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/investigation-28/lib.sh"
RUN="$1"
S="${NAME_PREFIX}t5s-$RUN"
prepare_machine
mint_token || exit 1
SSKEY="$APP_KEY"; unset APP_KEY
install_runner_dist || exit 1
build_ssctl "$SRC" || exit 1
start_gate_runner "$RUN" t5s || exit 1
mark() { say "PHASE $*"; echo "$(ts) ---- PHASE $* ----" >> "$STATE/ss-s.log"; }
ss_start s --name "$S" --max 2 --keep --runner-prefix "${NAME_PREFIX}t5s-r-$RUN-"
ss_wait s "SESSION ok" 1 120
sleep 5

mark "1: five jobs at once, maximum 2"
open_gate 1
wait_jobs '^p1 \(' 5 600
say "RESULT T5s phase 1: $(jobs_state '^p1 \(')"

mark "2: the maximum is set to 0, then two jobs are queued"
ss_ctl s max 0
ss_wait s "max sent=0" 1 120 || ss_wait s "MESSAGE" 1 1
sleep 5
open_gate 2
sleep 120
say "RESULT T5s phase 2 after 120 s with maximum 0: $(jobs_state '^p2 \(')"
mark "2b: the maximum is set back to 2"
ss_ctl s max 2
wait_jobs '^p2 \(' 2 600
say "RESULT T5s phase 2 at its end: $(jobs_state '^p2 \(')"

mark "3: the client is stopped, the scale set stays registered, then two jobs are queued"
ss_stop s
ss --mode list --name while-stopped
open_gate 3
sleep 150
say "RESULT T5s phase 3 after 150 s without a client: $(jobs_state '^p3 \(')"
mark "3b: the client starts again"
ss_start s --name "$S" --max 2 --keep --runner-prefix "${NAME_PREFIX}t5s-r2-$RUN-"
wait_jobs '^p3 \(' 2 600
say "RESULT T5s phase 3 at its end: $(jobs_state '^p3 \(')"

mark "4: the program acquires nothing, then one job is queued"
ss_ctl s acquire none
sleep 3
open_gate 4
sleep 180
say "RESULT T10 after 180 s without acquiring: $(jobs_state '^p4$')"
mark "4b: a classic runner with the same label starts"
d=$(new_runner_dir other)
register_classic "$d" "${NAME_PREFIX}t5s-other-$RUN" "$S" "$GROUP_NAME_PUBLIC" && start_runner "$d" other
sleep 90
say "RESULT T10 90 s after a classic runner with the same label came: $(jobs_state '^p4$')"
if ! jobs_state '^p4$' | grep -q '=completed/'; then
  mark "4c: the program acquires again"
  ss_ctl s acquire all
  wait_jobs '^p4$' 1 300
  say "RESULT T10 after the program acquires again: $(jobs_state '^p4$')"
fi
ss_stop s
stop_runner other; stop_runner gate
ss_show s
show_log other
show_all_runner_logs
sudo pkill -KILL -u "$INNER_USER" 2>/dev/null; sleep 2
ss --mode delete --name cleanup --delete-prefix "$S"
remove_my_runners "$RUN"
ss --mode list --name after
list_runners END
