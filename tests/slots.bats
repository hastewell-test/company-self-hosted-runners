#!/usr/bin/env bats
# The slots: each one holds a registered runner, and it is filled again
# whenever its runner is gone. Stand-ins take the place of GitHub and of the
# runner application.

load helpers
load runners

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

# setup names the folders of the test.
setup() {
  data="$BATS_TEST_TMPDIR/data"
  log="$BATS_TEST_TMPDIR/log"
  : > "$log"
}

# teardown ends the slots, the machines and the stand-in, also after a
# failure.
teardown() {
  kill "$slots" 2>/dev/null && wait "$slots" || true
  end_test_machines "$machine"
  [ ! -d "$data/$slot" ] || driver remove-data "$file" "$data/$slot"
  kill "$stand_in"
}

# keep_slots <answer of GitHub> ephemeral | persisted starts a runner system
# with one slot of this kind, and sets $machine to the name of its machine.
keep_slots() {
  start_stand_in "$1" idle
  if [ "$2" = ephemeral ]; then
    machine=test-ephemeral-1
    slot=
    file=$(minimal_configuration | write_configuration)
  else
    slot="slot-$$-$BATS_TEST_NUMBER"
    machine="test-$slot"
    file=$(minimal_configuration | sed 's/ephemeral: 1/ephemeral: 0/' | { cat; printf '  persisted:\n    - name: %s\n' "$slot"; } | write_configuration)
  fi
  "$BATS_FILE_TMPDIR/driver" keep-slots "$file" "$record" "$data" 2> "$log" 3>&- &
  slots=$!
}

# waiting is how often a runner began to wait for a job.
waiting() {
  grep -c "waits for a job" "$log"
}

# wait_for_runner <number> waits until the runner with this number waits for a
# job.
wait_for_runner() {
  timeout 100 bash -c 'until [ "$(grep -c "waits for a job" "$1")" -ge "$2" ]; do sleep 0.2; done' wait "$log" "$1"
}

# send_job gives the script on the standard input to the waiting runner.
send_job() {
  in_runner "$machine" sh -c 'cat > ~/job.part && mv ~/job.part ~/job'
}

# registered prints how many runners the record holds.
registered() {
  jq length "$record/registered-runners.json"
}

@test "an ephemeral slot gets a new machine after every job" {
  keep_slots good ephemeral
  wait_for_runner 1
  first=$(docker inspect --format '{{.Id}}' "$machine")
  send_job <<<'touch ~/left-by-the-job'
  wait_for_runner 2
  [ "$(docker inspect --format '{{.Id}}' "$machine")" != "$first" ]
  in_runner "$machine" sh -c '[ ! -e ~/left-by-the-job ]'
  [ "$(registered)" = 1 ]
}

@test "a persisted slot keeps its machine, and its runner is registered anew after every job" {
  keep_slots good persisted
  wait_for_runner 1
  first=$(docker inspect --format '{{.Id}}' "$machine")
  name=$(jq -r '.[0].name' "$record/registered-runners.json")
  send_job <<<'touch ~/left-by-the-job'
  wait_for_runner 2
  [ "$(docker inspect --format '{{.Id}}' "$machine")" = "$first" ]
  in_runner "$machine" sh -c '[ -e ~/left-by-the-job ]'
  [ "$(registered)" = 1 ]
  [ "$(jq -r '.[0].name' "$record/registered-runners.json")" != "$name" ]
}

@test "a slot is filled again when its machine is killed, and a persisted runner keeps its files" {
  keep_slots good persisted
  wait_for_runner 1
  in_runner "$machine" touch kept
  docker kill "$machine" >/dev/null
  wait_for_runner 2
  in_runner "$machine" ls kept
  [ "$(registered)" = 1 ]
}

@test "a slot is filled again when the runner application ends without a job" {
  keep_slots good persisted
  wait_for_runner 1
  machine_before=$(docker inspect --format '{{.Id}}' "$machine")
  in_runner "$machine" pkill -f run.sh
  wait_for_runner 2
  grep -q "ended without a job" "$log"
  [ "$(docker inspect --format '{{.Id}}' "$machine")" = "$machine_before" ]
}

@test "a slot goes on trying while GitHub registers no runner, and keeps its machine" {
  keep_slots failure persisted
  timeout 100 bash -c 'until [ "$(grep -c "the next try is in" "$1")" -ge 3 ]; do sleep 0.2; done' wait "$log"
  [ "$(grep -o 'the next try is in .*' "$log" | head -3 | tr '\n' ' ')" = "the next try is in 1s the next try is in 2s the next try is in 4s " ]
  in_runner "$machine" docker info >/dev/null
  # What may have been registered is removed again.
  [ "$(registered)" = 0 ]
}

@test "a slot that ends takes its machine and its registration with it" {
  keep_slots good persisted
  wait_for_runner 1
  kill "$slots"
  wait "$slots" || true
  [ -z "$(docker ps --all --quiet --filter "name=^$machine")" ]
  [ "$(registered)" = 0 ]
  [ -n "$(sudo ls -A "$data/$slot")" ]
}
