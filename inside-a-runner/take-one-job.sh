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

rm -f "$HOME/.took-a-job"
cd "$HOME"
./run.sh </dev/null || true
[ -e "$HOME/.took-a-job" ]
