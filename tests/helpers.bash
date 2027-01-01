# Shared steps of the tests: the test driver is built once for each file.

repository_root() {
  cd "$BATS_TEST_DIRNAME/.." && pwd
}

build_driver() {
  (cd "$(repository_root)" && go build -o "$BATS_FILE_TMPDIR/driver" ./tests/driver)
}

driver() {
  "$BATS_FILE_TMPDIR/driver" "$@"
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
