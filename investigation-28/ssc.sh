#!/usr/bin/env bash
# S12-T4: two scale sets with different names carry one shared label.
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/investigation-28/lib.sh"
RUN="$1"
L="${NAME_PREFIX}t4s-$RUN"
prepare_machine
mint_token || exit 1
SSKEY="$APP_KEY"; unset APP_KEY
install_runner_dist || exit 1
build_ssctl "$SRC" || exit 1
start_gate_runner "$RUN" t4s || exit 1
ss_start x --name "${NAME_PREFIX}t4s-set-x-$RUN" --labels "$L" --max 2 --runner-prefix "${NAME_PREFIX}t4s-x-r-$RUN-"
ss_start y --name "${NAME_PREFIX}t4s-set-y-$RUN" --labels "$L" --max 2 --runner-prefix "${NAME_PREFIX}t4s-y-r-$RUN-"
ss_wait x "SESSION ok" 1 120; ss_wait y "SESSION ok" 1 120
sleep 10
open_gate 1
wait_jobs '^single \(' 8 900
say "RESULT T4s single jobs, one after the other: set_x=$(jobs_state '^single \(' | tr ' ' '\n' | grep -c 'x-r-') set_y=$(jobs_state '^single \(' | tr ' ' '\n' | grep -c 'y-r-')"
jobs_state '^single \(' | tr ' ' '\n' | sed 's/^/  /'
open_gate 2
wait_jobs '^burst \(' 8 900
say "RESULT T4s eight jobs at once, each set with a maximum of 2: set_x=$(jobs_state '^burst \(' | tr ' ' '\n' | grep -c 'x-r-') set_y=$(jobs_state '^burst \(' | tr ' ' '\n' | grep -c 'y-r-')"
jobs_state '^burst \(' | tr ' ' '\n' | sed 's/^/  /'
ss_stop x; ss_stop y; stop_runner gate
ss_show x; ss_show y
show_all_runner_logs
sudo pkill -KILL -u "$INNER_USER" 2>/dev/null; sleep 2
remove_my_runners "$RUN"
ss --mode list --name after
list_runners END
