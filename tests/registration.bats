#!/usr/bin/env bats
# Registering the runners on GitHub: both kinds register with their labels,
# a persisted runner comes back as itself, a runner is made to take no new
# jobs and is removed, and a start cleans what a hard stop left behind.

load helpers
load github

setup_file() {
  require_github
  build_driver
  download_runner
}

setup() {
  require_github
  record="$BATS_TEST_TMPDIR/record"
  mkdir -p "$record"
  file=$(github_configuration < <(printf 'runners:\n  owner: test-owner\n  labels: [test-free]\nslots:\n  ephemeral: 1\n  persisted:\n    - name: %s\n' "$(unique_name persisted)") | write_configuration)
}

teardown() {
  for pid_file in "$BATS_FILE_TMPDIR"/runners/*.pid; do
    [ -e "$pid_file" ] && stop_runner "${pid_file%.pid}"
  done
  # Remove every runner that this test registered, also after a failure.
  for entry in $(jq -r '.[] | "\(.name)"' "$record/registered-runners.json" 2>/dev/null); do
    id=$(driver find "$file" "$entry" | jq -r '.runner.ID')
    [ "$id" != 0 ] && driver remove "$file" "$id" || true
  done
  for extra in "${extra_runners[@]}"; do driver remove "$file" "$extra" || true; done
}

runner_is() { # <id> <online|offline|absent>
  local answer
  answer=$(driver get "$file" "$1") || return 1
  case "$2" in
    online) jq -e '.found and .runner.Online' <<<"$answer" >/dev/null ;;
    offline) jq -e '.found and (.runner.Online | not)' <<<"$answer" >/dev/null ;;
    absent) jq -e '.found | not' <<<"$answer" >/dev/null ;;
  esac
}

@test "an ephemeral runner registers just in time with its labels and comes online" {
  name=$(unique_name ephemeral)
  run driver register-ephemeral "$file" "$name" "$record" "$BATS_TEST_TMPDIR/jit"
  [ "$status" -eq 0 ]
  id=$(jq -r .id <<<"$output")
  [ "$(jq -r '.[0].id' "$record/registered-runners.json")" = "$id" ]
  [ "$(jq -r '.[0].kind' "$record/registered-runners.json")" = ephemeral ]

  # GitHub does not write down that the update of such a runner is off.
  settings=$(base64 -d "$BATS_TEST_TMPDIR/jit" | jq -r '.[".runner"]' | base64 -d)
  [ "$(jq -r .DisableUpdate <<<"$settings")" = True ]

  folder=$(runner_folder "$name")
  start_runner "$folder" --jitconfig "$(cat "$BATS_TEST_TMPDIR/jit")"
  wait_until 120 runner_is "$id" online

  run driver get "$file" "$id"
  labels=$(jq -c '.runner.Labels | sort' <<<"$output")
  expected=$(jq -nc --arg p "processor:$(uname -m | sed 's/x86_64/x64/; s/aarch64/arm64/')" '["owner:test-owner","kind:ephemeral",$p,"test-free"] | sort')
  [ "$labels" = "$expected" ]

  run driver remove "$file" "$id"
  [ "$status" -eq 0 ]
  runner_is "$id" absent
  run driver remove "$file" "$id"
  [ "$status" -eq 0 ]
}

@test "a persisted runner registers with its own label and comes back as the same runner" {
  name=$(unique_name persisted)
  run driver register-persisted "$file" "$name" "$record" "$BATS_TEST_TMPDIR/token"
  [ "$status" -eq 0 ]
  mapfile -t arguments < <(jq -r '.arguments[]' <<<"$output")
  [[ " ${arguments[*]} " == *" --disableupdate "* ]]
  [[ " ${arguments[*]} " == *" --no-default-labels "* ]]

  folder=$(runner_folder "$name")
  (cd "$folder" && ACTIONS_RUNNER_INPUT_TOKEN="$(cat "$BATS_TEST_TMPDIR/token")" ./config.sh "${arguments[@]}" >"$folder.config.log" 2>&1)
  id=$(driver find "$file" "$name" | jq -r '.runner.ID')
  driver set-id "$file" "$name" "$record" "$id"
  start_runner "$folder"
  wait_until 120 runner_is "$id" online
  run driver get "$file" "$id"
  jq -e --arg own "runner:$name" '.runner.Labels | index($own)' <<<"$output"

  # A stop and a new start with the kept registration files give the same runner.
  stop_runner "$folder"
  start_runner "$folder"
  wait_until 120 runner_is "$id" online
  [ "$(driver find "$file" "$name" | jq -r '.runner.ID')" = "$id" ]
}

@test "a persisted runner that is made to take no new jobs carries no label any more, also no default label of GitHub" {
  sed -i 's/^runners:$/&\n  github-default-labels: true/' "$file"
  name=$(unique_name no-new-jobs)
  run driver register-persisted "$file" "$name" "$record" "$BATS_TEST_TMPDIR/token"
  mapfile -t arguments < <(jq -r '.arguments[]' <<<"$output")
  folder=$(runner_folder "$name")
  (cd "$folder" && ACTIONS_RUNNER_INPUT_TOKEN="$(cat "$BATS_TEST_TMPDIR/token")" ./config.sh "${arguments[@]}" >"$folder.config.log" 2>&1)
  id=$(driver find "$file" "$name" | jq -r '.runner.ID')
  driver set-id "$file" "$name" "$record" "$id"
  run driver get "$file" "$id"
  jq -e '.runner.Labels | index("self-hosted") != null and index("Linux") != null' <<<"$output"
  run driver take-no-new-jobs "$file" "$id"
  [ "$status" -eq 0 ]
  run driver get "$file" "$id"
  [ "$(jq -c '.runner.Labels' <<<"$output")" = null ]
  run driver has-job "$file" "$id"
  [ "$(jq -r '."has-job"' <<<"$output")" = false ]
}

@test "both kinds register in the runner group that the configuration names" {
  sed -i "s#^  organization: .*#&\n  runner-group: $TEST_RUNNER_GROUP#" "$file"
  ephemeral=$(unique_name group-ephemeral)
  run driver register-ephemeral "$file" "$ephemeral" "$record" "$BATS_TEST_TMPDIR/jit"
  [ "$status" -eq 0 ]
  persisted=$(unique_name group-persisted)
  run driver register-persisted "$file" "$persisted" "$record" "$BATS_TEST_TMPDIR/token"
  [ "$status" -eq 0 ]
  mapfile -t arguments < <(jq -r '.arguments[]' <<<"$output")
  folder=$(runner_folder "$persisted")
  (cd "$folder" && ACTIONS_RUNNER_INPUT_TOKEN="$(cat "$BATS_TEST_TMPDIR/token")" ./config.sh "${arguments[@]}" >"$folder.config.log" 2>&1)

  run driver runners-of-group "$file" "$TEST_RUNNER_GROUP"
  [ "$status" -eq 0 ]
  jq -e --arg e "$ephemeral" --arg p "$persisted" 'index($e) != null and index($p) != null' <<<"$output"
}

@test "a runner group that the organization does not have is refused" {
  sed -i "s#^  organization: .*#&\n  runner-group: no-such-group#" "$file"
  run driver register-ephemeral "$file" "$(unique_name no-group)" "$record" "$BATS_TEST_TMPDIR/jit"
  [ "$status" -eq 1 ]
  [[ "$output" == *'has no runner group "no-such-group"'* ]]
}

@test "a start removes the ephemeral runners that a hard stop left, and keeps the live ones" {
  left=$(unique_name left-behind)
  run driver register-ephemeral "$file" "$left" "$record" "$BATS_TEST_TMPDIR/jit-left"
  left_id=$(jq -r .id <<<"$output")
  alive=$(unique_name alive)
  run driver register-ephemeral "$file" "$alive" "$record" "$BATS_TEST_TMPDIR/jit-alive"
  alive_id=$(jq -r .id <<<"$output")
  folder=$(runner_folder "$alive")
  start_runner "$folder" --jitconfig "$(cat "$BATS_TEST_TMPDIR/jit-alive")"
  wait_until 120 runner_is "$alive_id" online
  # An entry whose registration never reached GitHub.
  jq '. + [{"name":"never-registered","kind":"ephemeral","id":0}]' "$record/registered-runners.json" > "$record/new" && mv "$record/new" "$record/registered-runners.json"

  run driver remove-leftovers "$file" "$record" "$alive"
  [ "$status" -eq 0 ]
  runner_is "$left_id" absent
  runner_is "$alive_id" online
  [ "$(jq -c '[.[].name]' <<<"$output")" = "[\"$alive\"]" ]

  # After a hard stop, GitHub still shows a dead runner as online for a while.
  run driver remove-leftovers "$file" "$record"
  [ "$status" -eq 0 ]
  runner_is "$alive_id" absent
  [ "$(jq length <<<"$output")" -eq 0 ]
}

@test "a persisted runner is refused when another runner carries its own label" {
  name=$(unique_name persisted)
  other_record="$BATS_TEST_TMPDIR/other"
  mkdir -p "$other_record"
  # A runner of "another runner system" that carries the same own label.
  other=$(unique_name other)
  run driver register-persisted "$file" "$name" "$other_record" "$BATS_TEST_TMPDIR/token"
  mapfile -t arguments < <(jq -r '.arguments[]' <<<"$output")
  arguments=("${arguments[@]/#$name/$other}")
  folder=$(runner_folder "$other")
  (cd "$folder" && ACTIONS_RUNNER_INPUT_TOKEN="$(cat "$BATS_TEST_TMPDIR/token")" ./config.sh "${arguments[@]}" >"$folder.config.log" 2>&1)
  extra_runners=("$(driver find "$file" "$other" | jq -r '.runner.ID')")

  run driver check-own-labels "$file" "$record"
  [ "$status" -eq 1 ]
  [[ "$output" == *"already carries the label \"runner:$name\""* ]]

  # The same runner is no obstacle when it is in the runner system's own record.
  jq -n --arg n "$other" '[{"name":$n,"kind":"persisted","id":0}]' > "$record/registered-runners.json"
  run driver check-own-labels "$file" "$record"
  [ "$status" -eq 0 ]
  rm "$record/registered-runners.json"
}
