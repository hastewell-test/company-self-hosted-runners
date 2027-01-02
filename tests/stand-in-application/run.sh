#!/bin/bash
# Stands in for the runner application of GitHub: it takes one job and lays the
# working folder out as GitHub's application does.
#
# A registration that starts with "job:" holds the job itself, a Bash script.
# With the registration "none" no job comes. With every other one, the
# application waits until a test writes the job to /home/runner/job.
set -eu

registration=$ACTIONS_RUNNER_INPUT_JITCONFIG
unset ACTIONS_RUNNER_INPUT_JITCONFIG
case $registration in
  none) exit 0 ;;
  job:*) printf '%s\n' "${registration#job:}" >/tmp/job ;;
  *)
    until [ -e /home/runner/job ]; do sleep 0.1; done
    mv /home/runner/job /tmp/job
    ;;
esac

export GITHUB_WORKSPACE=/home/runner/_work/repository/repository
export GITHUB_PATH=/tmp/path
: >"$GITHUB_PATH"
mkdir -p "$GITHUB_WORKSPACE"
# The application goes on with the steps that run in every case when this
# fails.
"$ACTIONS_RUNNER_HOOK_JOB_STARTED" || echo "the start of the job failed"
cd "$GITHUB_WORKSPACE"
while read -r folder; do PATH=$folder:$PATH; done <"$GITHUB_PATH"
export PATH
bash -eu /tmp/job || echo "the job failed"
