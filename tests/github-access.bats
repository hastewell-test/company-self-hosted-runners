#!/usr/bin/env bats
# The access to GitHub: the key of the app makes short-lived tokens of the
# installation, and a wrong key or place stops with a clear message.

load helpers
load github

# setup_file builds the test driver once for all tests.
setup_file() {
  build_driver
}

# setup stops a test that has no access to GitHub.
setup() {
  require_github
}

@test "the key makes a token of the installation that ends within an hour" {
  file=$(github_configuration < <(printf 'slots:\n  ephemeral: 1\n') | write_configuration)
  run driver token "$file"
  [ "$status" -eq 0 ]
  [ "$(jq -r .type <<<"$output")" = Bearer ]
  expires=$(date -d "$(jq -r .expires <<<"$output")" +%s)
  now=$(date +%s)
  [ "$expires" -gt "$now" ]
  [ "$expires" -le $((now + 3600)) ]
}

@test "a token is used until it ends, and then renewed" {
  file=$(github_configuration < <(printf 'slots:\n  ephemeral: 1\n') | write_configuration)
  run driver renewal "$file"
  [ "$status" -eq 0 ]
  [ "$(jq -r .holds <<<"$output")" = 1 ]
  [ "$(jq -r .ended <<<"$output")" = 2 ]
}

@test "a file that holds no key is refused with a clear message" {
  printf 'not a key\n' > "$BATS_TEST_TMPDIR/wrong.pem"
  file=$(github_configuration < <(printf 'slots:\n  ephemeral: 1\n') | sed "s#$TEST_APP_KEY_FILE#$BATS_TEST_TMPDIR/wrong.pem#" | write_configuration)
  run driver token "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'does not hold the private key of a GitHub App'* ]]
}

@test "a missing key file is refused" {
  file=$(github_configuration < <(printf 'slots:\n  ephemeral: 1\n') | sed "s#$TEST_APP_KEY_FILE#$BATS_TEST_TMPDIR/none.pem#" | write_configuration)
  run driver token "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'reading the private key of the app'* ]]
}

@test "an organization without the app is refused" {
  file=$(github_configuration < <(printf 'slots:\n  ephemeral: 1\n') | sed "s#organization: $TEST_ORGANIZATION#organization: github#" | write_configuration)
  run driver token "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'finding the installation of the app at github'* ]]
}
