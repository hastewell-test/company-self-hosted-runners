#!/bin/bash
set -euo pipefail

: "${CLAIM_FILE_OF_THIS_RUNNER:?}"

claimed_by_job=job

claim_runner_for_job() {
  local failure
  if failure=$(ln --symbolic --no-target-directory "$claimed_by_job" "$CLAIM_FILE_OF_THIS_RUNNER" 2>&1); then
    return
  fi
  if [ -L "$CLAIM_FILE_OF_THIS_RUNNER" ] || [ -e "$CLAIM_FILE_OF_THIS_RUNNER" ]; then
    echo "This runner is being removed, so it cannot run this job. Run the job again to give it to another runner." >&2
  else
    echo "claim-runner-for-job: could not mark the runner as busy, so the job does not run: $failure" >&2
  fi
  exit 1
}

claim_runner_for_job
