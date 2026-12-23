#!/usr/bin/env bash
# Test of planning piece 09: a job names its chain in its first step, and the working folder changes.
# Three kept classic runners on this machine:
#   w   nothing is added to the runner. The step of the workflow does everything.
#   wr  the same, and the last step of each job of a chain puts the normal folder back.
#   r   the runner has the command planning-09-chain, and a script before each job that puts the normal folder back.
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/planning-09/lib.sh"
RUN="$1"; LAST_JOB="$2"; WAIT="${3:-1800}"
prepare_machine
mint_token || exit 1
unset APP_KEY
install_runner_dist || exit 1

# what the runner r gets: the command, in a folder of its search path and in the tool folder of its work folder, and the script before a job
sudo -u "$INNER_USER" mkdir -p "$INNER_HOME/rbin"
sudo install -o root -g root -m 755 "$SRC/planning-09/chain" "$INNER_HOME/rbin/planning-09-chain"
hook=$(put_hook planning-09-reset.sh < "$SRC/planning-09/reset")

fail=0
for v in w wr r; do
  d=$(new_runner_dir "$v")
  INNER_PATH="$BASE_PATH"
  if [ "$v" = r ]; then
    INNER_PATH="$INNER_HOME/rbin:$BASE_PATH"
    set_runner_env "$d" "ACTIONS_RUNNER_HOOK_JOB_STARTED=$hook"
    sudo -u "$INNER_USER" mkdir -p "$d/_work/_tool"
    sudo install -o root -g root -m 755 "$SRC/planning-09/chain" "$d/_work/_tool/planning-09-chain"
  fi
  register_classic "$d" "${NAME_PREFIX}$v-$RUN" "${NAME_PREFIX}$v-$RUN" "$GROUP_NAME_PUBLIC" || { fail=1; continue; }
  start_runner "$d" "$v"
done
INNER_PATH="$BASE_PATH"

if [ "$fail" = 0 ]; then
  end=$(( $(date +%s) + WAIT ))
  for v in w wr r; do
    left=$(( end - $(date +%s) )); [ "$left" -lt 5 ] && left=5
    wait_log "$v" "Job $v-$LAST_JOB completed" "$left" && say "DONE the jobs of runner $v are through"
  done
  sleep 3
fi

for v in w wr r; do
  say "RESULT folders of runner $v at the end:"
  show_folders "$INNER_HOME/runners/$v"
done
for v in w wr r; do
  stop_runner "$v"
  echo "----- log of the runner application of runner $v (chosen lines)"
  grep -E 'Listening|Running job|completed with result|Exiting|rror|crash|Worker' "$STATE/$v.log" | sed 's/^/  | /'
done
for v in w wr r; do remove_runner "${NAME_PREFIX}$v-$RUN"; done
exit "$fail"
