#!/usr/bin/env bats
# Registering when GitHub does not answer as usual, and a runner that has a
# job. A stand-in answers in place of GitHub, because the real one does not
# give these answers when a test wants them.

load helpers

# setup_file builds the test driver and the stand-in once for all tests.
setup_file() {
  build_driver
  (cd "$(repository_root)" && go build -o "$BATS_FILE_TMPDIR/stand-in" ./tests/stand-in)
}

# setup makes a configuration.
setup() {
  file=$(minimal_configuration | write_configuration)
}

# teardown ends the stand-in.
teardown() {
  kill "$stand_in"
}

# start_stand_in good | no-answer | failure | empty  busy | just-busy | idle | unlisted | out-of-reach
# starts the stand-in, and the driver then talks to it. It sets $record to a new
# folder. It fails when the stand-in gives no address within 10 seconds.
start_stand_in() {
  record=$(mktemp -d "$BATS_TEST_TMPDIR/record-XXXXXX")
  "$BATS_FILE_TMPDIR/stand-in" "$1" "$2" "$record/registered-runners.json" > "$record/address" 2>/dev/null 3>&- &
  stand_in=$!
  timeout 10 bash -c 'until [ -s "$1" ]; do sleep 0.1; done' wait "$record/address"
  STAND_IN=$(cat "$record/address")
  export STAND_IN
}

# stays_until_it_is_removed <answer> registers a runner with this answer of
# GitHub. The entry stays, and the name that comes back removes the runner.
stays_until_it_is_removed() {
  start_stand_in "$1" idle
  run driver register "$file" "$record" "$record/jit" ephemeral
  [ "$status" -eq 1 ]
  [ "$(jq -c '[length, .[0].id]' "$record/registered-runners.json")" = '[1,0]' ]
  name=$(jq -r '.[0].name' "$record/registered-runners.json")
  [[ "$output" == *"\"stays\": \"$name\""* ]]
  run driver remove "$file" "$record" "$name"
  [ "$status" -eq 0 ]
  [ "$(jq length "$record/registered-runners.json")" = 0 ]
  [ "$(driver runners-on-github "$file" | jq length)" = 0 ]
}

@test "a runner is in the record before it is registered" {
  start_stand_in good idle
  run driver register "$file" "$record" "$record/jit" ephemeral
  [ "$status" -eq 0 ]
  name=$(jq -r .name <<<"$output")
  [ "$(jq -c . "$record/registered-runners.json.at-registration")" = "[{\"name\":\"$name\",\"place\":\"acme\",\"id\":0}]" ]
  [ "$(jq -c . "$record/registered-runners.json")" = "[{\"name\":\"$name\",\"place\":\"acme\",\"id\":1}]" ]
}

@test "a runner stays in the record when GitHub does not answer" {
  stays_until_it_is_removed no-answer
}

@test "a runner stays in the record when GitHub answers with a failure of its own" {
  stays_until_it_is_removed failure
}

@test "an answer without the id and the configuration is refused, and the runner stays in the record" {
  stays_until_it_is_removed empty
}

@test "a runner that has a job is not removed and stays in the record" {
  start_stand_in good busy
  name=$(driver register "$file" "$record" "$record/jit" ephemeral | jq -r .name)
  run driver has-job "$file" "$record" "$name"
  [ "$(jq -r '."has-job"' <<<"$output")" = true ]
  run driver remove "$file" "$record" "$name"
  [ "$status" -eq 1 ]
  [[ "$output" == *'the runner has a job'* ]]
  run driver remove-leftovers "$file" "$record"
  [ "$status" -eq 0 ]
  [ "$(jq -r '.[0].name' "$record/registered-runners.json")" = "$name" ]
  # The stand-in would have removed it, so the runner system did not ask for it.
  [ "$(driver runners-on-github "$file" | jq -r '.[0].name')" = "$name" ]
}

@test "a runner that got its job a moment ago is not removed and stays in the record" {
  start_stand_in good just-busy
  name=$(driver register "$file" "$record" "$record/jit" ephemeral | jq -r .name)
  run driver remove "$file" "$record" "$name"
  [ "$status" -eq 1 ]
  [[ "$output" == *'the runner has a job'* ]]
  [ "$(jq -r '.[0].name' "$record/registered-runners.json")" = "$name" ]
}

@test "a runner that is missing in the list of GitHub is removed by its id" {
  start_stand_in good unlisted
  name=$(driver register "$file" "$record" "$record/jit" ephemeral | jq -r .name)
  run driver remove "$file" "$record" "$name"
  [ "$status" -eq 0 ]
  [ "$(jq length "$record/registered-runners.json")" = 0 ]
  # The stand-in knows the runner no more, so the id is gone too.
  [ "$(curl -s -o /dev/null -w '%{http_code}' "${STAND_IN}orgs/acme/actions/runners/1")" = 404 ]
}

@test "a runner does not count as gone when the app does not reach the place any more" {
  start_stand_in good out-of-reach
  name=$(driver register "$file" "$record" "$record/jit" ephemeral | jq -r .name)
  run driver has-job "$file" "$record" "$name"
  [ "$status" -eq 1 ]
  run driver remove "$file" "$record" "$name"
  [ "$status" -eq 1 ]
  run driver remove-leftovers "$file" "$record"
  [ "$status" -eq 1 ]
  [ "$(jq -r '.[0].name' "$record/registered-runners.json")" = "$name" ]
}

@test "a runner of an entry of another place is not touched" {
  start_stand_in good idle
  name=$(driver register "$file" "$record" "$record/jit" ephemeral | jq -r .name)
  sed -i 's/organization: acme/organization: other/' "$file"
  run driver remove "$file" "$record" "$name"
  [ "$status" -eq 1 ]
  [[ "$output" == *'is registered at acme, and not at other'* ]]
  run driver has-job "$file" "$record" "$name"
  [ "$status" -eq 1 ]
  [[ "$output" == *'is registered at acme, and not at other'* ]]
  [ "$(driver runners-on-github "$file" | jq -r '.[0].name')" = "$name" ]
}

@test "a runner with the name of an entry and another id is a runner of somebody else" {
  start_stand_in good idle
  name=$(driver register "$file" "$record" "$record/jit" ephemeral | jq -r .name)
  jq '.[0].id = 2' "$record/registered-runners.json" > "$record/changed"
  mv "$record/changed" "$record/registered-runners.json"
  run driver remove-leftovers "$file" "$record"
  [ "$status" -eq 0 ]
  [ "$(jq length "$record/registered-runners.json")" = 0 ]
  [ "$(driver runners-on-github "$file" | jq -r '.[0].name')" = "$name" ]
}
