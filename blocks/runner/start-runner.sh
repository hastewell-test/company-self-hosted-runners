#!/bin/bash
set -euo pipefail

trap 'exit 143' TERM INT
: "${STARTED_MARKER:?}"

runner_program_folder=/home/runner
runners_folder=/storage/runners
just_in_time_runner_folder=$runners_folder/just-in-time
installed_marker=.runner-program-installed
leftovers_label_key=removed-at-start-of-runner

group_ids=$(id --groups runner | tr ' ' ,),$(stat --format %g /var/run/docker.sock)
as_runner="setpriv --reuid=runner --regid=runner --groups=$group_ids --"
export HOME=/home/runner
export RUNNER_MANUALLY_TRAP_SIG=1

log() {
  echo "start-runner: $*" >&2
}

copy_runner_program_into() {
  local folder=$1
  cp --archive "$runner_program_folder/." "$folder/"
  chown --recursive runner:runner "$folder"
  sync --file-system "$folder"
  touch "$folder/$installed_marker"
}

runner_program_is_installed_in() {
  local folder=$1
  [ -f "$folder/$installed_marker" ] &&
    cmp --silent "$runner_program_folder/bin/Runner.Listener.dll" "$folder/bin/Runner.Listener.dll"
}

install_runner_program() {
  local folder=$1
  if [ ! -d "$folder" ]; then
    rm --recursive --force "$folder.new"
    mkdir --parents "$folder.new"
    copy_runner_program_into "$folder.new"
    mv "$folder.new" "$folder"
  elif ! runner_program_is_installed_in "$folder"; then
    rm --force "$folder/$installed_marker"
    rm --recursive --force "$folder/bin" "$folder"/bin.* "$folder/externals" "$folder"/externals.* "$folder/_work/_update"
    copy_runner_program_into "$folder"
  fi
}

offer_label_for_leftovers_of_jobs() {
  local runner_folder=$1
  export LABEL_REMOVED_AT_RUNNER_START=$leftovers_label_key=$runner_folder
}

remove_leftovers_of_earlier_jobs() {
  local removed_projects project
  if ! removed_projects=$(sh /blocks/sandbox/remove-leftovers.sh "$LABEL_REMOVED_AT_RUNNER_START"); then
    log "could not remove all that earlier jobs of the runner left, so the rest stays until the runner program" \
      "starts again."
  fi
  for project in $removed_projects; do
    log "removed $project, because an earlier job of the runner left it."
  done
}

prepare_just_in_time_runner() {
  install_runner_program "$just_in_time_runner_folder"
}

run_just_in_time_runner() {
  install_runner_program "$just_in_time_runner_folder"
  cd "$just_in_time_runner_folder"
  offer_label_for_leftovers_of_jobs "$just_in_time_runner_folder"
  remove_leftovers_of_earlier_jobs
  touch "$STARTED_MARKER"
  export ACTIONS_RUNNER_INPUT_JITCONFIG="$JITCONFIG"
  exec env --unset JITCONFIG --unset STARTED_MARKER $as_runner ./run.sh
}

case ${1:-} in
  run-just-in-time) run_just_in_time_runner ;;
  prepare-just-in-time) prepare_just_in_time_runner ;;
  *)
    log "the command is neither run-just-in-time nor prepare-just-in-time: ${1:-}"
    exit 1
    ;;
esac
