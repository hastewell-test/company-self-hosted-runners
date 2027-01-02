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
driver keep-slots "$BATS_FILE_TMPDIR/configuration.yaml" "$BATS_FILE_TMPDIR/record" "$BATS_FILE_TMPDIR/data" &
slots=$!
"$@" || result=$?
kill "$slots"
wait "$slots" || true
exit "${result:-0}"
