# Shared steps of the tests.

# repository_root prints the folder of the repository.
repository_root() {
  cd "$BATS_TEST_DIRNAME/.." && pwd
}

# fails <command...> succeeds when the command fails. Bats does not see it when a
# command with a plain "!" in front fails.
fails() {
  if "$@"; then return 1; fi
}

# build_driver builds the test driver, once for each file of tests.
build_driver() {
  (cd "$(repository_root)" && go build -o "$BATS_FILE_TMPDIR/driver" ./tests/driver)
}

# driver runs the test driver.
driver() {
  "$BATS_FILE_TMPDIR/driver" "$@"
}

# build_basic_environment builds the image of the basic environment as $IMAGE.
build_basic_environment() {
  export IMAGE="basic-environment:test-$$"
  docker build --quiet --tag "$IMAGE" "$(repository_root)/images/basic-environment" >/dev/null
}

# remove_basic_environment removes that image.
remove_basic_environment() {
  docker image rm --force "$IMAGE" >/dev/null 2>&1 || true
}

# write_configuration writes its standard input as the configuration file of
# the test and prints its path.
write_configuration() {
  local file="$BATS_TEST_TMPDIR/configuration.yaml"
  cat > "$file"
  printf '%s' "$file"
}

# minimal_configuration prints the smallest valid configuration.
minimal_configuration() {
  cat <<'YAML'
github:
  organization: acme
  app:
    client-id: Iv23liExample
    private-key-file: key.pem
slots:
  ephemeral: 1
YAML
}

# processor prints the name of the processor kind in the labels.
processor() {
  case "$(uname -m)" in
    x86_64) echo x64 ;;
    aarch64) echo arm64 ;;
  esac
}

# build_stand_in builds the stand-in for GitHub, once for each file of tests.
build_stand_in() {
  (cd "$(repository_root)" && go build -o "$BATS_FILE_TMPDIR/stand-in" ./tests/stand-in)
}

# start_stand_in good | no-answer | failure | empty  busy | just-busy | idle | unlisted | forgotten | out-of-reach
# starts the stand-in, and the driver then talks to it. It sets $record to a new
# folder, unless a third argument gives one. It fails when the stand-in gives no address within 10 seconds.
start_stand_in() {
  record=${3:-$(mktemp -d "$BATS_TEST_TMPDIR/record-XXXXXX")}
  "$BATS_FILE_TMPDIR/stand-in" "$1" "$2" "$record/registered-runners.json" > "$record/address" 2>/dev/null 3>&- &
  stand_in=$!
  timeout 10 bash -c 'until [ -s "$1" ]; do sleep 0.1; done' wait "$record/address"
  STAND_IN=$(cat "$record/address")
  export STAND_IN
}
