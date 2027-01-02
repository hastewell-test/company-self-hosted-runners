#!/bin/bash
# Waits until no runner application runs on this runner any more.
# take-one-job.sh holds the lock while one runs.
#
# It fails when take-one-job.sh was ended before the application. Then the
# application may still run, and only a new start of the machine ends it surely.
set -euo pipefail

flock "$HOME/.takes-a-job" true
[ ! -e "$HOME/.application-runs" ]
