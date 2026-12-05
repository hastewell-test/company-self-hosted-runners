#!/bin/bash
set -euo pipefail

rm --force /run/started
trap 'exit 143' TERM INT

runner_program_folder=/home/runner
runners_folder=/storage/runners
just_in_time_runner_folder=$runners_folder/just-in-time
claimed_numbers_folder=$runners_folder/.claimed-numbers
installed_marker=.runner-program-installed

group_ids=$(id --groups runner | tr ' ' ,),$(stat --format %g /var/run/docker.sock)
as_runner="setpriv --reuid=runner --regid=runner --groups=$group_ids --"
export HOME=/home/runner
export RUNNER_MANUALLY_TRAP_SIG=1

log() {
  echo "start-runner: $1" >&2
}

wait_one_second() {
  sleep 1 &
  wait $!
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

run_forwarding_signals() {
  env --default-signal=INT "$@" 9>&- &
  runner_process_id=$!
  trap 'kill -TERM "$runner_process_id"; wait "$runner_process_id"; exit' TERM INT
  exit_code=0
  wait "$runner_process_id" || exit_code=$?
  trap 'exit 143' TERM INT
}

claim_runner_number() {
  mkdir --parents "$claimed_numbers_folder"
  while :; do
    for candidate in $(seq 1 "$RUNNER_COUNT"); do
      exec 9> "$claimed_numbers_folder/$candidate"
      if flock --nonblock 9; then
        runner_number=$candidate
        return
      fi
      exec 9>&-
    done
    wait_one_second
  done
}

wait_for_registration() {
  if [ ! -f .runner ]; then
    log "$runner_name waits for its registration."
    until [ -f .runner ]; do
      wait_one_second
    done
  fi
}

registration_was_removed() {
  local log_file
  log_file=$(ls --sort=time _diag/Runner_*.log 2> /dev/null | head --lines 1)
  [ -n "$log_file" ] &&
    grep --quiet --regexp "registration has been deleted from the server" \
      --regexp "no longer exists on the server" "$log_file"
}

forget_registration() {
  rm --force .runner .runner_migrated .credentials .credentials_migrated .credentials_rsaparams
}

prepare_just_in_time_runner() {
  install_runner_program "$just_in_time_runner_folder"
}

run_just_in_time_runner() {
  install_runner_program "$just_in_time_runner_folder"
  cd "$just_in_time_runner_folder"
  touch /run/started
  export ACTIONS_RUNNER_INPUT_JITCONFIG="$JITCONFIG"
  run_forwarding_signals env --unset JITCONFIG $as_runner ./run.sh
  exit "$exit_code"
}

run_persisted_runner() {
  : "${NAME_PREFIX:?}" "${RUNNER_COUNT:?}"
  claim_runner_number
  runner_name=$NAME_PREFIX-$runner_number
  install_runner_program "$runners_folder/$runner_name"
  cd "$runners_folder/$runner_name"
  touch /run/started
  while :; do
    wait_for_registration
    run_forwarding_signals $as_runner ./run.sh
    if ! registration_was_removed; then
      exit "$exit_code"
    fi
    log "GitHub has removed the registration of $runner_name, so it waits for a new one."
    forget_registration
  done
}

case ${1:-} in
  run-persisted) run_persisted_runner ;;
  run-just-in-time) run_just_in_time_runner ;;
  prepare-just-in-time) prepare_just_in_time_runner ;;
  *)
    log "the command is none of run-persisted, run-just-in-time and prepare-just-in-time: ${1:-}"
    exit 1
    ;;
esac
