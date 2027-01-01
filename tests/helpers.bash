# Shared steps of the tests.

# repository_root prints the folder of the repository.
repository_root() {
  cd "$BATS_TEST_DIRNAME/.." && pwd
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
