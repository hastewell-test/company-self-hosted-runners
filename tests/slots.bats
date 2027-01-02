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
  # The stand-in for GitHub gives a registration with this text.
  [ "$(grep -c only-in-the-registration "$log")" = 0 ]
}

@test "a runner takes no job while the folder of a name lies in the place of the normal one" {
  keep_slots good persisted
  wait_for_runner 1
  first=$(docker inspect --format '{{.Id}}' "$machine")
  send_job <<<'echo normal > file'
  wait_for_runner 2
  # The mount holds the folder in its place. It ends with the machine.
  send_job <<<'work-folder use issue-1; cd "$PWD"; echo one > file; sudo mount --bind ~/_work/repository ~/_work/repository'
  wait_for_runner 3
  grep -B 1 "waits for a job" "$log" | tail -2 | grep -q "putting the working folders of the runner .* back"
  [ "$(docker inspect --format '{{.Id}}' "$machine")" != "$first" ]
  # The normal folder is back before the next job comes.
  [ "$(in_runner "$machine" cat _work/repository/repository/file)" = normal ]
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

@test "a runner that works on after its connection is lost gets no second runner application next to it" {
  keep_slots good persisted
  wait_for_runner 1
  in_runner "$machine" timeout 20 sh -c 'until pgrep -f "^/bin/bash ./[r]un.sh" >/dev/null; do sleep 0.1; done'
  pkill -KILL -f "docker exec .*$machine.*take-one-job.sh"
  # The next try comes 10 seconds after the registration at the latest.
  sleep 15
  grep -q "the connection to the runner .* is lost" "$log"
  [ "$(waiting)" = 1 ]
  [ "$(in_runner "$machine" pgrep -cf '^/bin/bash ./run.sh')" = 1 ]
  send_job <<<'touch ~/left-by-the-job'
  wait_for_runner 2
  in_runner "$machine" sh -c '[ -e ~/left-by-the-job ]'
  [ "$(in_runner "$machine" pgrep -cf '^/bin/bash ./run.sh')" = 1 ]
}

@test "a runner whose first program is gone is started anew, and never has two runner applications" {
  keep_slots good persisted
  wait_for_runner 1
  first=$(docker inspect --format '{{.Id}}' "$machine")
  in_runner "$machine" timeout 20 sh -c 'until pgrep -f "^/bin/bash ./[r]un.sh" >/dev/null; do sleep 0.1; done'
  in_runner "$machine" pkill -KILL -f take-one-job.sh
  wait_for_runner 2
  [ "$(docker inspect --format '{{.Id}}' "$machine")" != "$first" ]
  in_runner "$machine" timeout 20 sh -c 'until pgrep -f "^/bin/bash ./[r]un.sh" >/dev/null; do sleep 0.1; done'
  [ "$(in_runner "$machine" pgrep -cf '^/bin/bash ./run.sh')" = 1 ]
}

@test "a persisted slot keeps its machine when a job ends the Docker of the runner as its last step" {
  keep_slots good persisted
  wait_for_runner 1
  first=$(docker inspect --format '{{.Id}}' "$machine")
  send_job <<<'sudo kill "$(sudo cat /run/machine/docker.pid)"; while docker info >/dev/null 2>&1; do sleep 0.1; done'
  wait_for_runner 2
  [ "$(docker inspect --format '{{.Id}}' "$machine")" = "$first" ]
  in_runner "$machine" docker info >/dev/null
}

@test "a runner that always says that a job has ended does not register without a pause" {
  keep_slots good persisted
  wait_for_runner 1
  in_runner "$machine" sh -c "while true; do touch ~/.took-a-job; pkill -f '^/bin/bash ./run.sh'; sleep 0.1; done" 3>&- &
  sleep 25
  echo "$(waiting) registrations"
  [ "$(waiting)" -ge 2 ]
  [ "$(waiting)" -le 4 ]
}

@test "a slot goes on trying while GitHub registers no runner, and keeps its machine" {
  keep_slots failure persisted
  timeout 100 bash -c 'until grep -q "the next try is in" "$1"; do sleep 0.2; done' wait "$log"
  first=$(docker inspect --format '{{.Id}}' "$machine")
  timeout 100 bash -c 'until [ "$(grep -c "the next try is in" "$1")" -ge 5 ]; do sleep 0.2; done' wait "$log"
  # 10 seconds lie between two registrations, until the doubled time is longer.
  [ "$(grep -o 'the next try is in .*' "$log" | sed -n 's/.* //p' | head -5 | tr '\n' ' ')" = "10s 10s 10s 10s 16s " ]
  [ "$(docker inspect --format '{{.Id}}' "$machine")" = "$first" ]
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

@test "an ephemeral slot that ends removes its waiting runner first and its machine after" {
  keep_slots good ephemeral
  wait_for_runner 1
  since=$(date +%s)
  kill "$slots"
  wait "$slots" || true
  [ "$(registered)" = 0 ]
  ended=$(docker events --since "$since" --until "$(date +%s)" --filter "container=$machine" --filter event=die --format '{{.TimeNano}}')
  removed=$(date --reference "$record/removed" +%s%N)
  [ "$removed" -lt "$ended" ]
}
