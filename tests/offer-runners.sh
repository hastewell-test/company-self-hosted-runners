#!/bin/bash
# Runs the runner system for the real jobs of the workflow jobs-on-a-runner, from
# its image and with its commands. While two of these jobs run, it stops the runner
# system. One of the two ends first, and a job that asks only for the runner group
# waits from then on. The stop must wait for the other one, and no runner may take
# the job that waits. Then the runner system starts again.
#
# It needs the variables of tests/github.bash, ISOLATION, SLOT, the name of the
# slot, and JOBS, the address of the list of the jobs of this workflow run.
set -euo pipefail

BATS_TEST_DIRNAME=$(cd "$(dirname "$0")" && pwd)
BATS_FILE_TMPDIR=$(mktemp -d)
for file in helpers runners github commands; do source "$BATS_TEST_DIRNAME/$file.bash"; done

# jobs_in <state> <name...> says whether all these jobs are in this state.
jobs_in() {
  local state=$1 states
  shift
  states=$(gh api "$JOBS" --jq '.jobs[] | "\(.name) \(.status)"')
  for job in "$@"; do grep -q "$job $state$" <<<"$states" || return 1; done
}

# log_of_the_system adds the log of the runner system to the file $output.
log_of_the_system() {
  runner_system logs 2>&1 | tee -a "$output"
}

require_github
build_system
configure <<YAML
  runner-group: $TEST_RUNNER_GROUP
runners:
  labels: [$SLOT]
slots:
  ephemeral: 1
  persisted:
    - name: $SLOT
YAML
output="$BATS_FILE_TMPDIR/output"
runner_system start
wait_until 1200 jobs_in in_progress ends-first-during-a-stop ends-last-during-a-stop
log_of_the_system >/dev/null
runner_system stop | tee "$BATS_FILE_TMPDIR/stop"
for runner in ephemeral-1 "$SLOT"; do
  grep -q "The job on $runner still runs" "$BATS_FILE_TMPDIR/stop"
  grep -q "The job on $runner has ended" "$BATS_FILE_TMPDIR/stop"
done
jobs_in completed ends-first-during-a-stop ends-last-during-a-stop
jobs_in queued asks-only-for-the-group
echo "The job that asks only for the group waited during the whole stop."
runner_system start
wait_until 600 jobs_in completed asks-only-for-the-group
log_of_the_system
runner_system stop
runner_system remove

# What GitHub sends for a job names the file of its workflow. The runner
# application keeps it in its own log, which does not come out of a runner.
if grep -q "jobs-on-a-runner.yml" "$output"; then
  echo "the runner application printed what GitHub sent for a job"
  exit 1
fi
