# Shared steps of the tests that run slots with stand-ins for GitHub and for the
# runner application.

# setup_file builds the parts once.
setup_file() {
  build_driver
  build_stand_in
  build_runner_parts
}

# teardown_file removes the image.
teardown_file() {
  remove_basic_environment
}

# setup makes the folder that is kept. Its path is short, because the path of a
# socket has a limit.
setup() {
  kept=$(mktemp -d)
  mkdir "$kept/record"
  log="$BATS_TEST_TMPDIR/log"
  : > "$log"
}

# teardown ends the slots, the machines and the stand-in, also after a
# failure.
teardown() {
  kill "$slots" 2>/dev/null && wait "$slots" || true
  [ -z "$machine" ] || end_test_machines "$machine"
  for data in "$kept"/persisted-runners/*; do driver remove-data "$file" "$data"; done
  kill "$stand_in"
  rm -r "$kept"
}

# keep_slot <answer of GitHub> ephemeral | persisted starts a runner system
# with one slot of this kind, and sets $machine to the name of its machine.
keep_slot() {
  start_stand_in "$1" idle "$kept/record"
  if [ "$2" = ephemeral ]; then
    machine=ephemeral-1
    slot=
    file=$(minimal_configuration | write_configuration)
  else
    slot="slot-$$-$BATS_TEST_NUMBER"
    machine="persisted-$slot"
    file=$(minimal_configuration | sed 's/ephemeral: 1/ephemeral: 0/' | { cat; printf '  persisted:\n    - name: %s\n' "$slot"; } | write_configuration)
  fi
  run_system
}

# run_system starts the runner system with the configuration in $file.
run_system() {
  "$BATS_FILE_TMPDIR/driver" run "$file" "$kept" 2>> "$log" 3>&- &
  slots=$!
}

# ask <command...> sends a command to the runner system.
ask() {
  driver ask "$file" "$kept" "$@"
}

# waiting is how often a runner began to wait for a job.
waiting() {
  grep -c "waits for a job" "$log"
}

# wait_for_log <number> <text> waits until the log holds the text so many times.
wait_for_log() {
  timeout 100 bash -c 'until [ "$(grep -c "$3" "$1")" -ge "$2" ]; do sleep 0.2; done' wait "$log" "$1" "$2"
}

# wait_for_runner <number> waits until the runner with this number waits for a
# job.
wait_for_runner() {
  wait_for_log "$1" "waits for a job"
}

# send_job gives the script on the standard input to the waiting runner.
send_job() {
  in_runner "$machine" sh -c 'cat > ~/job.part && mv ~/job.part ~/job'
}

# registered prints how many runners the record holds.
registered() {
  jq length "$record/registered-runners.json"
}

# say_that_the_runner_is busy | just-busy | idle changes what the stand-in for
# GitHub answers about the runner.
say_that_the_runner_is() {
  curl -fsS "${STAND_IN}state/$1"
}
