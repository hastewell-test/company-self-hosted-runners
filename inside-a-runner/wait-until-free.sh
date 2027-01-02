#!/bin/bash
# Waits until no runner application runs on this runner any more.
# take-one-job.sh holds the lock while one runs.
set -euo pipefail

flock "$HOME/.takes-a-job" true
