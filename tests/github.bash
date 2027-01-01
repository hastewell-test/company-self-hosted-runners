# Shared steps of the tests that talk to GitHub. They need:
#   TEST_ORGANIZATION   the organization where test runners are registered
#   TEST_APP_CLIENT_ID  the client ID of the app for the runners
#   TEST_APP_KEY_FILE   the file with the private key of that app
#   TEST_RUNNER_GROUP   a runner group of that organization besides "Default"
#   GITHUB_TOKEN        a token that reads public releases of GitHub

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

# unique_name prints a runner name that no other test run uses.
unique_name() {
  printf 'test-%s-%s-%s' "$1" "${GITHUB_RUN_ID:-local}" "$(uname -m)"
}

# download_runner puts the newest runner application into $BATS_FILE_TMPDIR.
download_runner() {
  local version arch
  version=$(curl -fsS -H "Authorization: Bearer $GITHUB_TOKEN" \
    https://api.github.com/repos/actions/runner/releases/latest | jq -r .tag_name)
  version=${version#v}
  case "$(uname -m)" in
    x86_64) arch=x64 ;;
    aarch64) arch=arm64 ;;
  esac
  curl -fsSL -o "$BATS_FILE_TMPDIR/runner.tar.gz" \
    "https://github.com/actions/runner/releases/download/v$version/actions-runner-linux-$arch-$version.tar.gz"
}

# runner_folder <name> unpacks a fresh runner application and prints its folder.
runner_folder() {
  local folder="$BATS_FILE_TMPDIR/runners/$1"
  mkdir -p "$folder"
  tar -xzf "$BATS_FILE_TMPDIR/runner.tar.gz" -C "$folder"
  printf '%s' "$folder"
}

# start_runner <folder> [arguments] starts the runner application in its own
# process group and keeps its process id in <folder>.pid.
start_runner() {
  local folder=$1
  shift
  (cd "$folder" && exec setsid ./run.sh "$@" >"$folder.log" 2>&1) &
  printf '%s' "$!" > "$folder.pid"
}

# stop_runner <folder> ends the process group of the runner application.
stop_runner() {
  local pid
  pid=$(cat "$1.pid" 2>/dev/null) || return 0
  kill -TERM -- "-$pid" 2>/dev/null || true
  for _ in $(seq 30); do kill -0 "$pid" 2>/dev/null || break; sleep 1; done
  kill -KILL -- "-$pid" 2>/dev/null || true
  rm -f "$1.pid"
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
