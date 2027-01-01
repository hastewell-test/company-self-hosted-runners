# Shared steps of the tests that talk to GitHub. They need:
#   TEST_ORGANIZATION   the organization where test runners are registered
#   TEST_APP_CLIENT_ID  the client ID of the app for the runners
#   TEST_APP_KEY_FILE   the file with the private key of that app
#   TEST_RUNNER_GROUP   a runner group of that organization besides "Default"

# require_github fails when one of the values above is missing.
require_github() {
  : "${TEST_ORGANIZATION:?the tests that talk to GitHub need TEST_ORGANIZATION}"
  : "${TEST_APP_CLIENT_ID:?the tests that talk to GitHub need TEST_APP_CLIENT_ID}"
  : "${TEST_APP_KEY_FILE:?the tests that talk to GitHub need TEST_APP_KEY_FILE}"
  : "${TEST_RUNNER_GROUP:?the tests that talk to GitHub need TEST_RUNNER_GROUP}"
}

# github_configuration prints a configuration for the test organization,
# followed by the lines of its standard input.
github_configuration() {
  cat <<YAML
github:
  organization: $TEST_ORGANIZATION
  app:
    client-id: $TEST_APP_CLIENT_ID
    private-key-file: $TEST_APP_KEY_FILE
YAML
  cat
}

# wait_until <seconds> <command...> runs the command every 5 seconds until it
# succeeds, and fails after the given time.
wait_until() {
  local seconds=$1
  shift
  local end=$(( $(date +%s) + seconds ))
  until "$@"; do
    [ "$(date +%s)" -lt "$end" ] || return 1
    sleep 5
  done
}
