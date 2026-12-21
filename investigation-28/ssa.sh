#!/usr/bin/env bash
# S12-T2 and S12-T6: one scale set with the official client, the settings inside a runner configuration, and the labels of a scale set.
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/investigation-28/lib.sh"
RUN="$1"
A="${NAME_PREFIX}t2-$RUN"                      # no labels given
B="${NAME_PREFIX}t6b-$RUN"; BL="${NAME_PREFIX}t6b-label-$RUN"   # one label that is not the name
C="${NAME_PREFIX}t6c-$RUN"; CL="${NAME_PREFIX}t6c-label-$RUN"   # the default labels of a runner, and one label of its own
prepare_machine
mint_token || exit 1
SSKEY="$APP_KEY"; unset APP_KEY
install_runner_dist || exit 1
build_ssctl "$SRC" || exit 1
ss --mode list --name before
ss_start a --name "$A" --max 2 --dump-jit --runner-prefix "${NAME_PREFIX}t2-r-$RUN-"
ss_start b --name "$B" --labels "$BL" --max 1 --runner-prefix "${NAME_PREFIX}t6b-r-$RUN-"
ss_start c --name "$C" --labels "self-hosted,linux,X64,$CL" --only-label "$CL" --max 1 --runner-prefix "${NAME_PREFIX}t6c-r-$RUN-"
T0=$(date +%s)
ss_wait a "JobCompleted" 2 360
ss_wait b "JobCompleted" 1 240
ss_wait c "JobCompleted" 1 240
sleep 5
list_runners AFTER-JOBS
ss --mode list --name while-running
# the job that asks for the name of set B, while B has a label that is not its name: watch it for 150 s in all
left=$(( 150 - ( $(date +%s) - T0 ) )); [ "$left" -gt 0 ] && sleep "$left"
say "T6 the job t6-b-by-name after $(( $(date +%s) - T0 )) s: $(jobs_state '^t6-b-by-name$')"
say "T6 messages of set B that name this job: $(ss_count b 't6-b-by-name')"
ss_stop a; ss_stop b; ss_stop c
ss_show a; ss_show b; ss_show c
show_all_runner_logs
ss --mode list --name after-stop
# let the waiting job end: a classic runner whose label is the name of set B takes it
d=$(new_runner_dir last)
register_classic "$d" "${NAME_PREFIX}t6-last-$RUN" "$B" "$GROUP_NAME_PUBLIC" --ephemeral && start_runner "$d" last && wait_exit last 180
show_log last
say "T6 the job t6-b-by-name at the end: $(jobs_state '^t6-b-by-name$')"
remove_my_runners "$RUN"
list_runners END
