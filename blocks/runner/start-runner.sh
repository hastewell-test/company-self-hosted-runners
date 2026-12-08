#!/bin/bash
set -euo pipefail

trap 'exit 143' TERM INT
rm --force /run/started

runner_program_folder=/home/runner
runners_folder=/storage/runners
just_in_time_runner_folder=$runners_folder/just-in-time
claimed_numbers_folder=$runners_folder/.claimed-numbers
installed_marker=.runner-program-installed
forget_registration_request=.forget-registration
checks_without_job_before_stopping=5
checks_without_job=0
stop_was_requested=no
leftovers_label_key=removed-at-start-of-runner

group_ids=$(id --groups runner | tr ' ' ,),$(stat --format %g /var/run/docker.sock)
as_runner="setpriv --reuid=runner --regid=runner --groups=$group_ids --"
export HOME=/home/runner
export RUNNER_MANUALLY_TRAP_SIG=1

log() {
  echo "start-runner: $1" >&2
}

wait_one_second() {
  sleep 1 &
  wait $! || true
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

request_stop() {
  if [ "$stop_was_requested" = no ]; then
    log "the runner was asked to stop, so it lets a running job finish and stops once it has had no job for a few seconds."
  fi
  stop_was_requested=yes
}

is_asked_to_stop() {
  [ "$stop_was_requested" = yes ]
}

run_until_asked_and_without_job_for_a_while() {
  local is_asked=$1
  env --default-signal=INT "${@:2}" 9>&- &
  runner_process_id=$!
  trap request_stop TERM INT
  while kill -0 "$runner_process_id" 2> /dev/null; do
    if is_asked_and_has_had_no_job_for_a_while "$is_asked"; then
      kill -TERM "$runner_process_id" 2> /dev/null || true
    fi
    wait_one_second
  done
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

runner_runs_job() {
  local process_name_file process_name
  for process_name_file in /proc/[0-9]*/comm; do
    if read -r process_name 2> /dev/null < "$process_name_file" && [ "$process_name" = Runner.Worker ]; then
      return 0
    fi
  done
  return 1
}

is_asked_to_forget_registration() {
  [ -e "$forget_registration_request" ]
}

is_asked_to_stop_or_forget_registration() {
  is_asked_to_stop || is_asked_to_forget_registration
}

is_asked_and_has_had_no_job_for_a_while() {
  local is_asked=$1
  if ! "$is_asked" || runner_runs_job; then
    checks_without_job=0
    return 1
  fi
  checks_without_job=$((checks_without_job + 1))
  if ((checks_without_job < checks_without_job_before_stopping)); then
    return 1
  fi
  checks_without_job=0
}

forget_registration_if_asked() {
  if is_asked_to_forget_registration; then
    log "$runner_name forgets its registration, because the registrar asked for it, and waits for a new one."
    forget_registration
    rm --force "$forget_registration_request"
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
  touch /run/started
  export ACTIONS_RUNNER_INPUT_JITCONFIG="$JITCONFIG"
  run_until_asked_and_without_job_for_a_while is_asked_to_stop env --unset JITCONFIG $as_runner ./run.sh
  exit "$exit_code"
}

run_persisted_runner() {
  : "${NAME_PREFIX:?}" "${RUNNER_COUNT:?}"
  claim_runner_number
  runner_name=$NAME_PREFIX-$runner_number
  install_runner_program "$runners_folder/$runner_name"
  cd "$runners_folder/$runner_name"
  offer_label_for_leftovers_of_jobs "$runners_folder/$runner_name"
  touch /run/started
  while :; do
    forget_registration_if_asked
    wait_for_registration
    remove_leftovers_of_earlier_jobs
    run_until_asked_and_without_job_for_a_while is_asked_to_stop_or_forget_registration $as_runner ./run.sh
    if is_asked_to_stop; then
      exit "$exit_code"
    fi
    if is_asked_to_forget_registration; then
      continue
    fi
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
