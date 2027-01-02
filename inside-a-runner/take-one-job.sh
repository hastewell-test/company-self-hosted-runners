#!/bin/bash
# Starts the runner application for one job, as the user of the runner. The
# registration for that job comes through the standard input, so that no
# command line shows it.
#
# The runner application ends with 0 in most cases, also when it found no
# GitHub. So this program ends with 1 when no job began.
set -euo pipefail

ACTIONS_RUNNER_INPUT_JITCONFIG=$(</dev/stdin)
ACTIONS_RUNNER_HOOK_JOB_STARTED=$(dirname "$0")/before-job.sh
export ACTIONS_RUNNER_INPUT_JITCONFIG ACTIONS_RUNNER_HOOK_JOB_STARTED
# The image of GitHub sets this variable. With it, the application would also
# print its own log, which holds what GitHub sends for the job, such as the
# contents of a private commit message. So the log stays inside the runner.
unset ACTIONS_RUNNER_PRINT_LOG_TO_STDOUT

# wait-until-free.sh waits for this lock. The runner application does not get
# it, because a program that a job leaves running would hold it too.
exec 9>"$HOME/.takes-a-job"
flock 9
touch "$HOME/.application-runs"

rm -f "$HOME/.took-a-job"
cd "$HOME"
./run.sh </dev/null 9>&- || true
rm -f "$HOME/.application-runs"
[ -e "$HOME/.took-a-job" ]
