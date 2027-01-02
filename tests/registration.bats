#!/usr/bin/env bats
# Registering the runners on GitHub: both kinds register for one job with their
# labels, a persisted runner registers anew on the same machine, a start cleans
# what a hard stop left behind, and no runner of somebody else is removed.

load helpers
load github

# setup_file builds the test driver and the machine of the runners once.
setup_file() {
  require_github
  build_driver
  build_basic_environment
}

# teardown_file removes the image of the machine.
teardown_file() {
  remove_basic_environment
}

# setup makes a configuration with one slot of each kind, and two records: ours
# and the one of another runner system. The name of the slot has a capital
# letter, because a runner is found by its name as GitHub keeps it.
setup() {
  require_github
  slot="Test-${GITHUB_RUN_ID:-local}-$(uname -m)-$BATS_TEST_NUMBER"
  file=$(github_configuration < <(printf 'runners:\n  owner: test-owner\n  labels: [test-free]\nslots:\n  ephemeral: 1\n  persisted:\n    - name: %s\n' "$slot") | write_configuration)
  ours="$BATS_TEST_TMPDIR/ours"
  others="$BATS_TEST_TMPDIR/others"
  mkdir -p "$ours" "$others"
  : > "$BATS_TEST_TMPDIR/registered"
  : > "$BATS_TEST_TMPDIR/machines"
}

# teardown removes the machines and the runners of the test, also after a
# failure.
teardown() {
  local machine record name
  while read -r machine; do docker rm --force "$machine" >/dev/null; done < "$BATS_TEST_TMPDIR/machines"
  while read -r record name; do
    jq -e --arg n "$name" 'any(.[]; .name == $n)' "$record/registered-runners.json" >/dev/null || continue
    driver remove "$file" "$record" "$name"
  done < "$BATS_TEST_TMPDIR/registered"
}

# register <record> ephemeral | persisted <slot> registers a runner. It sets
# $name to its name, and $jit to the file with its configuration.
register() {
  local record=$1
  shift
  jit=$(mktemp "$BATS_TEST_TMPDIR/jit-XXXXXX")
  name=$(driver register "$file" "$record" "$jit" "$@" | jq -r .name)
  [ -n "$name" ]
  echo "$record $name" >> "$BATS_TEST_TMPDIR/registered"
}

# start_machine starts a machine in which no runner runs yet, and sets $machine
# to its name.
start_machine() {
  machine=$(docker run --detach "$IMAGE" sleep infinity)
  echo "$machine" >> "$BATS_TEST_TMPDIR/machines"
}

# start_runner <machine> <file> starts GitHub's runner application in a machine
# with the configuration in the file.
start_runner() {
  docker exec --detach "$1" ./run.sh --jitconfig "$(cat "$2")"
}

# setting_of_runner <setting> prints a setting of the runner application from the
# configuration in $jit.
setting_of_runner() {
  base64 -d "$jit" | jq -r '.[".runner"]' | base64 -d | jq -r --arg s "$1" '.[$s]'
}

# on_github <name> prints a runner as GitHub lists it, and nothing when GitHub
# does not list it.
on_github() {
  driver runners-on-github "$file" | jq -c --arg n "$1" '.[]? | select(.name == $n)'
}

# is_online <name> says whether GitHub lists the runner as online.
is_online() {
  [ "$(on_github "$1" | jq -r .status)" = online ]
}

# record_holds <record> <names as JSON> says whether the record holds these
# runners and no other.
record_holds() {
  [ "$(jq -c '[.[]?.name] | sort' "$1/registered-runners.json")" = "$(jq -c sort <<<"$2")" ]
}

# labels_of <name> prints the labels of a runner on GitHub, in order.
labels_of() {
  on_github "$1" | jq -c '[.labels[].name] | sort'
}

@test "an ephemeral runner registers for one job, with its labels and no update, and is removed" {
  register "$ours" ephemeral
  [[ "$name" == ephemeral-* ]]
  [ "$(jq -r '.[0].id' "$ours/registered-runners.json")" = "$(on_github "$name" | jq -r .id)" ]
  # GitHub does not write down that the update of such a runner is off.
  [ "$(setting_of_runner DisableUpdate)" = True ]
  [ "$(setting_of_runner Ephemeral)" = True ]
  [ "$(labels_of "$name")" = "$(jq -nc --arg p "processor:$(processor)" '["owner:test-owner","kind:ephemeral",$p,"test-free"] | sort')" ]

  start_machine
  start_runner "$machine" "$jit"
  wait_until 120 is_online "$name"
  run driver has-job "$file" "$ours" "$name"
  [ "$(jq -r '."has-job"' <<<"$output")" = false ]

  run driver remove "$file" "$ours" "$name"
  [ "$status" -eq 0 ]
  [ -z "$(on_github "$name")" ]
  record_holds "$ours" '[]'
}

@test "GitHub's runner application takes the registration without a command line, and keeps its own log to itself" {
  register "$ours" ephemeral
  machine=$(docker run --detach --volume "$(repository_root)/inside-a-runner:/opt/runner-system:ro" "$IMAGE" sleep infinity)
  echo "$machine" >> "$BATS_TEST_TMPDIR/machines"
  docker exec --interactive "$machine" /opt/runner-system/take-one-job.sh < "$jit" > "$BATS_TEST_TMPDIR/output" 2>&1 3>&- &
  wait_until 120 is_online "$name"
  cat "$BATS_TEST_TMPDIR/output"
  grep -q "Listening for Jobs" "$BATS_TEST_TMPDIR/output"
  # Every line of its own log has such a word, and the log is in a file.
  docker exec "$machine" grep -rq " INFO " _diag
  ! grep -q " INFO " "$BATS_TEST_TMPDIR/output"
}

@test "a persisted runner registers anew on the same machine, which keeps its files" {
  register "$ours" persisted "$slot"
  [[ "$name" == "$slot"-* ]]
  [ "$(setting_of_runner Ephemeral)" = True ]
  first=$name
  start_machine
  start_runner "$machine" "$jit"
  wait_until 120 is_online "$first"
  labels_of "$first" | jq -e --arg own "runner:$slot" 'index($own) != null and index("kind:persisted") != null'
  docker exec "$machine" sh -c 'mkdir -p _work && echo kept > _work/left-by-a-job'

  docker restart --time 0 "$machine" >/dev/null
  driver remove "$file" "$ours" "$first"
  register "$ours" persisted "$slot"
  [ "$name" != "$first" ]
  start_runner "$machine" "$jit"
  wait_until 120 is_online "$name"
  labels_of "$name" | jq -e --arg own "runner:$slot" 'index($own) != null'
  [ "$(docker exec "$machine" cat _work/left-by-a-job)" = kept ]
}

@test "both kinds carry GitHub's default labels when the setting asks for them" {
  sed -i 's/^runners:$/&\n  github-default-labels: true/' "$file"
  register "$ours" ephemeral
  labels_of "$name" | jq -e --arg p "$(processor | tr a-z A-Z)" 'index("self-hosted") != null and index("Linux") != null and index($p) != null'
  register "$ours" persisted "$slot"
  labels_of "$name" | jq -e --arg p "$(processor | tr a-z A-Z)" 'index("self-hosted") != null and index("Linux") != null and index($p) != null'
}

@test "GitHub takes the longest name that a slot may have" {
  # Letters outside ASCII and a space count as one character each.
  long="é ビルド $(printf 'x%.0s' $(seq 31))"
  sed -i "s/$slot/$long/" "$file"
  register "$ours" persisted "$long"
  [ "$(jq -n --arg name "$name" '$name | length')" -eq 64 ]
  [ -n "$(on_github "$name")" ]
}

@test "both kinds register in the runner group that the configuration names" {
  sed -i "s#^  organization: .*#&\n  runner-group: $TEST_RUNNER_GROUP#" "$file"
  register "$ours" ephemeral
  ephemeral=$name
  register "$ours" persisted "$slot"
  run driver runners-of-group "$file" "$TEST_RUNNER_GROUP"
  [ "$status" -eq 0 ]
  jq -e --arg e "$ephemeral" --arg p "$name" 'index($e) != null and index($p) != null' <<<"$output"
}

@test "a runner group that the organization does not have is refused" {
  sed -i "s#^  organization: .*#&\n  runner-group: no-such-group#" "$file"
  run driver register "$file" "$ours" "$BATS_TEST_TMPDIR/jit" ephemeral
  [ "$status" -eq 1 ]
  [[ "$output" == *'has no runner group "no-such-group"'* ]]
}

@test "a runner that GitHub refuses leaves nothing in the record" {
  many=$(seq -s, -f 'label-%g' 101)
  sed -i "s/labels: .*/labels: [$many]/" "$file"
  run driver register "$file" "$ours" "$BATS_TEST_TMPDIR/jit" ephemeral
  [ "$status" -eq 1 ]
  [[ "$output" == *'registering the runner'* ]]
  record_holds "$ours" '[]'
}

@test "a start removes the runners of both kinds that a hard stop left, and keeps the live ones" {
  register "$ours" ephemeral
  left=$name
  register "$ours" persisted "$slot"
  dead=$name
  start_machine
  start_runner "$machine" "$jit"
  wait_until 120 is_online "$dead"
  register "$ours" ephemeral
  alive=$name
  # A hard stop came right after GitHub had registered a runner, or before.
  register "$ours" ephemeral
  without_id=$name
  jq --arg n "$without_id" --arg place "${TEST_ORGANIZATION,,}" 'map(if .name == $n then .id = 0 end) + [{"name":"never-registered","place":$place,"id":0}]' \
    "$ours/registered-runners.json" > "$ours/changed"
  mv "$ours/changed" "$ours/registered-runners.json"

  run driver remove-leftovers "$file" "$ours" "$alive"
  [ "$status" -eq 0 ]
  [ -z "$(on_github "$left")" ]
  [ -z "$(on_github "$without_id")" ]
  # GitHub still shows a dead runner as online for a while.
  [ -z "$(on_github "$dead")" ]
  [ -n "$(on_github "$alive")" ]
  record_holds "$ours" "[\"$alive\"]"
}

@test "a start removes no runner of somebody else" {
  register "$others" ephemeral
  id=$(on_github "$name" | jq .id)
  # The same id under another name, and the same runner at another place.
  jq -n --argjson id "$id" --arg n "$name" --arg place "${TEST_ORGANIZATION,,}" \
    '[{"name":"another-name","place":$place,"id":$id}, {"name":$n,"place":"another-place","id":$id}]' > "$ours/registered-runners.json"
  run driver remove-leftovers "$file" "$ours"
  [ "$status" -eq 0 ]
  [ -n "$(on_github "$name")" ]
  record_holds "$ours" '[]'
}

@test "a persisted runner is refused when a runner of somebody else carries its own label" {
  register "$others" persisted "$slot"
  run driver check-own-labels "$file" "$ours"
  [ "$status" -eq 1 ]
  [[ "$output" == *"already carries the label \"runner:$slot\""* ]]
  # A runner with the name of an entry and another id is a stranger too.
  jq '.[0].id = 1' "$others/registered-runners.json" > "$ours/registered-runners.json"
  run driver check-own-labels "$file" "$ours"
  [ "$status" -eq 1 ]
  # A runner that the record holds is no stranger.
  run driver check-own-labels "$file" "$others"
  [ "$status" -eq 0 ]
}
