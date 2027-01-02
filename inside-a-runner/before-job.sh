#!/bin/bash
# Runs on the runner before every job, before its first step and before a
# container of the job starts. The runner application calls it through the
# variable ACTIONS_RUNNER_HOOK_JOB_STARTED.
set -euo pipefail

programs=$(dirname "$0")
work=/home/runner/_work

touch "$HOME/.took-a-job"

# The last job may have left the folder of its chain at the place of the
# working folder, also when it was stopped in the middle.
sudo --preserve-env=GITHUB_WORKSPACE "$programs/job-chain" put-back

# A job container sees only the folder of the work, and there under /__w. So
# the command for the chains is copied there. It is copied anew for every job,
# because a job can change it.
sudo rm -rf "$work/_programs"
install -D "$programs/job-chain" "$work/_programs/job-chain"
printf '%s\n' "$work/_programs" /__w/_programs >>"$GITHUB_PATH"
