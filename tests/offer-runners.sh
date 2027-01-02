#!/bin/bash
# Offers a persisted and an ephemeral runner for the workflow jobs-on-a-runner,
# until the command in the arguments ends. It needs the variables of
# tests/github.bash and ISOLATION, and SLOT, the name of the slot.
set -euo pipefail

BATS_TEST_DIRNAME=$(cd "$(dirname "$0")" && pwd)
BATS_FILE_TMPDIR=$(mktemp -d)
source "$BATS_TEST_DIRNAME/helpers.bash"
source "$BATS_TEST_DIRNAME/runners.bash"
source "$BATS_TEST_DIRNAME/github.bash"

require_github
build_driver
build_runner_parts real
mkdir "$BATS_FILE_TMPDIR/record"
github_configuration >"$BATS_FILE_TMPDIR/configuration.yaml" <<YAML
  runner-group: $TEST_RUNNER_GROUP
runners:
  labels: [$SLOT]
slots:
  ephemeral: 1
  persisted:
    - name: $SLOT
YAML
output="$BATS_FILE_TMPDIR/output"
driver keep-slots "$BATS_FILE_TMPDIR/configuration.yaml" "$BATS_FILE_TMPDIR/record" "$BATS_FILE_TMPDIR/data" >"$output" 2>&1 &
slots=$!
"$@" || result=$?
kill "$slots"
wait "$slots" || true
# What GitHub sends for a job names the file of its workflow. The runner
# application keeps it in its own log, which does not come out of a runner.
if grep -q "jobs-on-a-runner.yml" "$output"; then
  echo "the runner application printed what GitHub sent for a job"
  exit 1
fi
cat "$output"
exit "${result:-0}"
