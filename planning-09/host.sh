#!/usr/bin/env bash
# Test of planning piece 09: a job names its chain in its first step, and the working folder changes.
# Three kept classic runners on this machine:
#   w   nothing is added to the runner. The step of the workflow does everything.
#   wr  the same, and the last step of each job of a chain puts the normal folder back.
#   r   the runner has the command planning-09-chain, and a script before each job that puts the normal folder back.
# Two kept machines behind a runner scale set. Each is one kept folder that gets a new registration for each job:
#   sw  like w
#   sr  like r
set -u
SRC="$(cd "$(dirname "$0")/.." && pwd)"
. "$SRC/planning-09/lib.sh"
RUN="$1"; WAIT="${2:-1800}"
CLASSIC="w wr r"; CLASSIC_LAST="15-g1"
SETS="${3-sw sr}"; SETS_LAST="08-n2"
prepare_machine
mint_token || exit 1
SSKEY="$APP_KEY"; unset APP_KEY
install_runner_dist || exit 1

# what the runners r and sr get: the command, in a folder of the search path and in the tool folder of the work folder, and the script before a job
sudo -u "$INNER_USER" mkdir -p "$INNER_HOME/rbin"
sudo install -o root -g root -m 755 "$SRC/planning-09/chain" "$INNER_HOME/rbin/planning-09-chain"
hook=$(put_hook planning-09-reset.sh < "$SRC/planning-09/reset")

# prepare_dir TAG -> the folder of one runner; the tags r and sr get the command and the script
prepare_dir() {
  local v="$1" d; d=$(new_runner_dir "$v")
  case "$v" in r|sr)
    set_runner_env "$d" "ACTIONS_RUNNER_HOOK_JOB_STARTED=$hook"
    as_inner "$d" mkdir -p _work/_tool
    sudo install -o root -g root -m 755 "$SRC/planning-09/chain" "$d/_work/_tool/planning-09-chain";;
  esac
  echo "$d"
}
path_of() { case "$1" in r|sr) echo "$INNER_HOME/rbin:$BASE_PATH";; *) echo "$BASE_PATH";; esac; }

fail=0
for v in $CLASSIC; do
  d=$(prepare_dir "$v")
  INNER_PATH=$(path_of "$v")
  register_classic "$d" "${NAME_PREFIX}$v-$RUN" "${NAME_PREFIX}$v-$RUN" "$GROUP_NAME_PUBLIC" || { fail=1; continue; }
  start_runner "$d" "$v"
done
INNER_PATH="$BASE_PATH"

sets_ok=""
if [ -n "$SETS" ] && build_ssctl "$SRC"; then
  for v in $SETS; do
    d=$(prepare_dir "$v")
    put_spawn "$SRC" "$v" "$(path_of "$v")"
    ss_start "$v" --name "${NAME_PREFIX}$v-$RUN" --labels "${NAME_PREFIX}$v-$RUN" --max 1 --runner-prefix "${NAME_PREFIX}$v-r-$RUN-"
    sets_ok="$sets_ok $v"
  done
fi

end=$(( $(date +%s) + WAIT ))
if [ "$fail" = 0 ]; then
  for v in $CLASSIC; do
    left=$(( end - $(date +%s) )); [ "$left" -lt 5 ] && left=5
    wait_log "$v" "Job $v-$CLASSIC_LAST completed" "$left" && say "DONE the jobs of runner $v are through"
  done
fi
for v in $sets_ok; do
  left=$(( end - $(date +%s) )); [ "$left" -lt 5 ] && left=5
  ss_wait "$v" "JobCompleted.*job=\"$v-$SETS_LAST\"" "$left" && say "DONE the jobs of the scale set $v are through"
done
sleep 5

for v in $CLASSIC $sets_ok; do
  say "RESULT folders of runner $v at the end:"
  show_folders "$INNER_HOME/runners/$v"
done
for v in $sets_ok; do ss_stop "$v"; ss_show "$v"; done
for v in $CLASSIC; do stop_runner "$v"; done
for v in $CLASSIC $sets_ok; do
  echo "----- log of the runner application of runner $v (chosen lines)"
  grep -E 'SPAWN|Listening|Running job|completed with result|Exiting|rror|crash' "$STATE/$v.log" | sed 's/^/  | /'
done
for v in $CLASSIC; do remove_runner "${NAME_PREFIX}$v-$RUN"; done
exit "$fail"
