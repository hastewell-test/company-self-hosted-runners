#!/bin/bash
# Runs on the runner before every job, before its first step and before a
# container of the job starts. The runner application calls it through the
# variable ACTIONS_RUNNER_HOOK_JOB_STARTED.
set -euo pipefail

programs=$(dirname "$0")
work=/home/runner/_work

# When this fails, the slot only thinks that no job began. It must not stop what
# follows.
touch "$HOME/.took-a-job" || true

# The normal folder already lies in its place, because put-folders-back.sh ran
# before the runner asked for this job. Here the folder of a repository that is
# new on this runner becomes its normal one, and the log of the job says what was
# set aside. A failure of this program does not stop the whole job, because the
# runner application goes on with the steps that run in every case.
sudo --preserve-env=GITHUB_WORKSPACE "$programs/work-folder" put-back

# A job container sees only the folder of the work, and there under /__w. So
# the command work-folder is copied there. It is copied anew for every job,
# because a job can change it. No repository can have a name with an @, so the
# name of this folder is free.
sudo rm -rf "$work/@programs"
install -D "$programs/work-folder" "$work/@programs/work-folder"
printf '%s\n' "$work/@programs" /__w/@programs >>"$GITHUB_PATH"
