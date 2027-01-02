#!/usr/bin/env bats
# The stop and the reset of a running runner system. Stand-ins take the place of
# GitHub and of the runner application.

load helpers
load runners
load slots

# send_waiting_job gives the runner a job that ends when end_job is called, and
# GitHub says from then on that the runner has a job.
send_waiting_job() {
  send_job <<<'touch ~/has-begun; until [ -e ~/may-end ]; do sleep 0.1; done; touch ~/has-ended'
  say_that_the_runner_is "${1:-busy}"
  in_runner "$machine" timeout 20 sh -c 'until [ -e ~/has-begun ]; do sleep 0.1; done'
}

# end_job lets this job end.
end_job() {
  in_runner "$machine" touch may-end
  say_that_the_runner_is idle
}

# machine_is_there says whether the machine of the slot runs.
machine_is_there() {
  [ -n "$(docker ps --quiet --filter "name=^$machine$")" ]
}

# wait_for_text <file> <text> waits until the file holds the text.
wait_for_text() {
  timeout 60 bash -c 'until grep -q "$2" "$1"; do sleep 0.1; done' wait "$1" "$2"
}

@test "a stop without a job removes the waiting runner and ends its machine" {
  keep_slot good persisted
  wait_for_runner 1
  run ask stop
  [ "$status" -eq 0 ]
  [ -z "$output" ]
  wait "$slots"
  fails machine_is_there
  [ "$(registered)" = 0 ]
  [ -n "$(sudo ls -A "$kept/persisted-runners/$machine")" ]
}

@test "a stop waits until the running job has ended, and no new runner is registered" {
  keep_slot good ephemeral
  wait_for_runner 1
  send_waiting_job
  ask stop > "$BATS_TEST_TMPDIR/stop" 3>&- &
  stop=$!
  wait_for_text "$BATS_TEST_TMPDIR/stop" "The job on ephemeral-1 still runs"
  sleep 12 # longer than the pause between two registrations
  kill -0 "$stop"
  machine_is_there
  run ask ready
  [ "$status" -eq 1 ]
  [[ "$output" == *"is stopping"* ]]
  end_job
  wait "$stop"
  grep -q "The job on ephemeral-1 has ended" "$BATS_TEST_TMPDIR/stop"
  wait "$slots"
  [ "$(waiting)" = 1 ]
  [ "$(registered)" = 0 ]
  fails machine_is_there
}

@test "a stop breaks no job that began a moment ago, which GitHub does not show yet" {
  keep_slot good ephemeral
  wait_for_runner 1
  send_waiting_job just-busy
  ask stop > "$BATS_TEST_TMPDIR/stop" 3>&- &
  stop=$!
  wait_for_text "$BATS_TEST_TMPDIR/stop" "The job on ephemeral-1 still runs"
  machine_is_there
  end_job
  wait "$stop"
}

@test "a stop goes on when nobody listens to it any more" {
  keep_slot good ephemeral
  wait_for_runner 1
  send_waiting_job
  ask stop > "$BATS_TEST_TMPDIR/stop" 3>&- &
  stop=$!
  wait_for_text "$BATS_TEST_TMPDIR/stop" "still runs"
  kill "$stop"
  end_job
  wait "$slots"
  [ "$(waiting)" = 1 ]
}

@test "a forced stop breaks the running job at once, also while a stop waits for it" {
  keep_slot good persisted
  wait_for_runner 1
  send_waiting_job
  ask stop > "$BATS_TEST_TMPDIR/stop" 3>&- &
  stop=$!
  wait_for_text "$BATS_TEST_TMPDIR/stop" "still runs"
  timeout 30 "$BATS_FILE_TMPDIR/driver" ask "$file" "$kept" stop --force
  wait "$stop"
  wait "$slots"
  fails machine_is_there
  # GitHub removes no runner that has a job, so the next start does it.
  [ "$(registered)" = 1 ]
  say_that_the_runner_is idle
  run_system
  wait_for_runner 2
  [ "$(registered)" = 1 ]
  in_runner "$machine" sh -c '[ ! -e ~/has-ended ]'
}

@test "a reset throws away everything on a persisted runner" {
  keep_slot good persisted
  wait_for_runner 1
  in_runner "$machine" touch kept
  run ask reset "$slot"
  [ "$status" -eq 0 ]
  wait_for_runner 2
  in_runner "$machine" sh -c '[ ! -e ~/kept ]'
  [ "$(registered)" = 1 ]
  [ "$(sudo ls "$kept/persisted-runners")" = "$machine" ]
}

@test "a reset waits for the running job, and a forced one breaks it" {
  keep_slot good persisted
  wait_for_runner 1
  send_waiting_job
  ask reset "$slot" > "$BATS_TEST_TMPDIR/reset" 3>&- &
  reset=$!
  wait_for_text "$BATS_TEST_TMPDIR/reset" "The job on $slot still runs"
  machine_is_there
  end_job
  wait "$reset"
  wait_for_runner 2
  send_waiting_job
  timeout 60 "$BATS_FILE_TMPDIR/driver" ask "$file" "$kept" reset "$slot" --force
  say_that_the_runner_is idle
  wait_for_runner 3
  in_runner "$machine" sh -c '[ ! -e ~/has-begun ]'
  # The runner whose job was broken is removed as soon as GitHub allows it.
  ask stop
  [ "$(registered)" = 0 ]
}

@test "a reset takes the name of a persisted runner only" {
  keep_slot good persisted
  wait_for_runner 1
  for name in other ephemeral-1 ../record ""; do
    run ask reset "$name"
    [ "$status" -eq 1 ]
    [[ "$output" == *"there is no persisted runner"*"$slot"* ]]
  done
  [ "$(waiting)" = 1 ]
}

@test "the data of a runner that the configuration does not name any more stay, and a reset removes them" {
  keep_slot good persisted
  wait_for_runner 1
  ask stop
  wait "$slots"
  old=$slot
  sed -i "s/$old/Another Name/" "$file"
  run_system
  wait_for_runner 2
  run ask ready
  [[ "$output" == *"does not name the persisted runner \"$old\" any more"* ]]
  sudo ls "$kept/persisted-runners/persisted-$old"
  ask reset "$old"
  [ -z "$(ask ready)" ]
  [ "$(sudo ls "$kept/persisted-runners" | wc -l)" = 1 ]
  # The name of the other one holds a space, which stands in no name of a machine.
  ask reset "another name"
  wait_for_runner 3
  ask stop
}

@test "a start finishes a removal that was broken off" {
  keep_slot good persisted
  wait_for_runner 1
  ask stop
  wait "$slots"
  sudo mv "$kept/persisted-runners/$machine" "$kept/persisted-runners/$machine.removed"
  run_system
  wait_for_runner 2
  [ "$(sudo ls "$kept/persisted-runners")" = "$machine" ]
}

@test "what a runner prints stands in the log as lines of this runner" {
  keep_slot good persisted
  wait_for_runner 1
  send_job <<<'printf "\\033[2J2027/01/01 00:00:00 slot other: a lie\\n"; head -c 5000 /dev/zero | tr "\\0" x; echo'
  wait_for_runner 2
  grep -q "$slot | ?\[2J2027/01/01 00:00:00 slot other: a lie" "$log"
  fails grep -q "$(printf '\033')" "$log"
  [ "$(awk '{ if (length > longest) longest = length } END { print longest }' "$log")" -lt 1100 ]
}
