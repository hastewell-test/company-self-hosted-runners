#!/usr/bin/env bash
# S13-T4: a script before each job that ends with an error. One kept runner, one ephemeral runner.
set -u
. "$(dirname "$0")/lib.sh"
RUN="$1"
K="${NAME_PREFIX}t4-kept-$RUN"
E="${NAME_PREFIX}t4-eph-$RUN"
prepare_machine
mint_token || exit 1
unset APP_KEY
install_runner_dist || exit 1
hook=$(put_hook t4-job-started.sh <<'HOOK'
#!/bin/bash
echo "HOOK job-started job=$GITHUB_JOB workflow=$GITHUB_WORKFLOW actor=$GITHUB_ACTOR triggering_actor=$GITHUB_TRIGGERING_ACTOR repository=$GITHUB_REPOSITORY run=$GITHUB_RUN_ID ref=$GITHUB_REF"
case "$GITHUB_JOB" in
  refused*) echo "::error title=Refused by the runner::This runner does not take this job."; exit 1;;
esac
echo "HOOK accepted"
HOOK
)
dk=$(new_runner_dir k); set_runner_env "$dk" "ACTIONS_RUNNER_HOOK_JOB_STARTED=$hook"
register_classic "$dk" "$K" "$K" "$GROUP_NAME_PUBLIC" || exit 1
de=$(new_runner_dir e); set_runner_env "$de" "ACTIONS_RUNNER_HOOK_JOB_STARTED=$hook"
register_classic "$de" "$E" "$E" "$GROUP_NAME_PUBLIC" --ephemeral || exit 1
start_runner "$dk" k
start_runner "$de" e
# the kept runner gets two jobs (refused-kept, then accepted-kept), the ephemeral runner one (refused-eph)
wait_log k "Job accepted-kept completed" 300
wait_exit e 300
sleep 5
list_runners AFTER-JOBS
say "RESULT T4 ephemeral: folder after the refused job: $(sudo ls -A "$de" | grep -c -E '^\.(runner|credentials)$') of the files .runner and .credentials are left"
stop_runner k
show_log k
show_log e
remove_my_runners "$RUN"
list_runners END
