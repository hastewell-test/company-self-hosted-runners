#!/usr/bin/env bats
# The configuration: every setting is read, checked where it enters, and
# refused with a clear message when it is wrong.

load helpers

# setup_file builds the test driver once for all tests.
setup_file() {
  build_driver
}

@test "the full example is read with every value" {
  file=$(write_configuration <<'YAML'
github:
  organization: acme
  runner-group: Builders
  app:
    client-id: Iv23liExample
    private-key-file: app-private-key.pem
runners:
  owner: octocat
  labels: [large-disk]
  github-default-labels: true
slots:
  ephemeral: 3
  persisted:
    - name: build-1
    - name: build-2
computer:
  start-with-computer: true
  limits: {processors: 4, memory: 8GiB}
cache:
  size: 50GiB
  logins:
    - registry: ghcr.io
      username: octocat
      token-file: ghcr-token.txt
  named-images:
    fetched:
      - name: ghcr.io/acme/tool
      - name: ghcr.io/acme/builder:2.4
    built:
      - name: registry.acme.internal/base-tools
        recipe: recipes/base-tools/Dockerfile
YAML
)
  run driver configuration "$file"
  [ "$status" -eq 0 ]
  folder=$(dirname "$file")
  [ "$(jq -r .GitHub.Organization <<<"$output")" = acme ]
  [ "$(jq -r .GitHub.RunnerGroup <<<"$output")" = Builders ]
  [ "$(jq -r .GitHub.App.PrivateKeyFile <<<"$output")" = "$folder/app-private-key.pem" ]
  [ "$(jq -r .Runners.Owner <<<"$output")" = octocat ]
  [ "$(jq -c .Runners.Labels <<<"$output")" = '["large-disk"]' ]
  [ "$(jq -r .Runners.GitHubDefaultLabels <<<"$output")" = true ]
  [ "$(jq -r .Slots.Ephemeral <<<"$output")" = 3 ]
  [ "$(jq -c '[.Slots.Persisted[].Name]' <<<"$output")" = '["build-1","build-2"]' ]
  [ "$(jq -r .Computer.StartWithComputer <<<"$output")" = true ]
  [ "$(jq -r .Computer.Limits.Processors <<<"$output")" = 4 ]
  [ "$(jq -r .Computer.Limits.MemoryBytes <<<"$output")" = 8589934592 ]
  [ "$(jq -r .Cache.SizeBytes <<<"$output")" = 53687091200 ]
  [ "$(jq -r '.Cache.Logins[0].TokenFile' <<<"$output")" = "$folder/ghcr-token.txt" ]
  [ "$(jq -c '.Cache.NamedImages.Fetched' <<<"$output")" = '[{"Name":"ghcr.io/acme/tool","Version":""},{"Name":"ghcr.io/acme/builder","Version":"2.4"}]' ]
  [ "$(jq -r '.Cache.NamedImages.Built[0].Recipe' <<<"$output")" = "$folder/recipes/base-tools/Dockerfile" ]
}

@test "the optional settings have their defaults" {
  file=$(minimal_configuration | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 0 ]
  [ "$(jq -r .GitHub.RunnerGroup <<<"$output")" = Default ]
  [ "$(jq -r .Runners.Owner <<<"$output")" = "" ]
  [ "$(jq -r .Runners.GitHubDefaultLabels <<<"$output")" = false ]
  [ "$(jq -r .Slots.Persisted <<<"$output")" = null ]
  [ "$(jq -r .Computer.StartWithComputer <<<"$output")" = false ]
  [ "$(jq -r .Cache.SizeBytes <<<"$output")" = 0 ]
}

@test "a repository takes the place of an organization" {
  file=$(minimal_configuration | sed 's#organization: acme#repository: acme/tools#' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 0 ]
  [ "$(jq -c .GitHub.Repository <<<"$output")" = '{"Owner":"acme","Name":"tools"}' ]
  [ "$(jq -r .GitHub.RunnerGroup <<<"$output")" = "" ]
}

@test "an absolute path is kept as it is" {
  file=$(minimal_configuration | sed 's#private-key-file: key.pem#private-key-file: /secrets/key.pem#' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 0 ]
  [ "$(jq -r .GitHub.App.PrivateKeyFile <<<"$output")" = /secrets/key.pem ]
}

@test "an unknown setting stops the start and is named in the words of the person" {
  file=$( { minimal_configuration; echo "colour: blue"; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'there is no setting "colour" at this place'* ]]
}

@test "a misspelled setting inside a section stops the start" {
  file=$(minimal_configuration | sed 's/client-id/client id/' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'there is no setting "client id" at this place'* ]]
}

@test "a setting in a wrong form stops the start and says what the setting takes" {
  file=$( { minimal_configuration; printf 'runners:\n  labels: "two\\nlines"\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'this setting takes a list'* ]]
  file=$( { minimal_configuration; printf 'runners:\n  labels: large\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'this setting takes a list, not "large"'* ]]
  file=$( { minimal_configuration; printf 'runners:\n  github-default-labels: 7\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'this setting takes true or false, not "7"'* ]]
  file=$( { minimal_configuration; printf 'runners:\n  owner: [a]\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'this setting takes a text' ]]
}

@test "an empty file, a missing file and a second document are refused" {
  file=$(write_configuration </dev/null)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'is empty'* ]]
  run driver configuration "$BATS_TEST_TMPDIR/none.yaml"
  [ "$status" -eq 1 ]
  [[ "$output" == *'reading the configuration file'* ]]
  file=$( { minimal_configuration; echo "---"; minimal_configuration; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'one document only'* ]]
}

@test "the place of the runners must be one organization or one repository" {
  file=$(minimal_configuration | sed 's#organization: acme#organization: acme\n  repository: acme/tools#' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'not both'* ]]
  file=$(minimal_configuration | sed '/organization:/d' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'needs "organization" or "repository"'* ]]
  file=$(minimal_configuration | sed 's#organization: acme#repository: acme#' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'"owner/name"'* ]]
  file=$(minimal_configuration | sed 's#organization: acme#organization: "ac me"#' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'is not a GitHub login'* ]]
}

@test "a runner group exists only with an organization" {
  file=$(minimal_configuration | sed 's#organization: acme#repository: acme/tools\n  runner-group: Default#' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'only with "github.organization"'* ]]
}

@test "the app needs its client ID and its key file" {
  file=$(minimal_configuration | sed '/client-id/d' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'"github.app.client-id" is missing'* ]]
  file=$(minimal_configuration | sed '/private-key-file/d' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'"github.app.private-key-file" is missing'* ]]
}

@test "a free label may not start with a word of the made labels" {
  for label in owner:me kind:fast Processor:x64 RUNNER:build-1; do
    file=$( { minimal_configuration; printf 'runners:\n  labels: ["%s"]\n' "$label"; } | write_configuration)
    run driver configuration "$file"
    [ "$status" -eq 1 ]
    [[ "$output" == *'which the runner system uses for the labels it makes'* ]]
  done
  for label in ' kind:persisted' '\tkind:persisted' 'kind:persisted '; do
    file=$( { minimal_configuration; printf 'runners:\n  labels: ["%s"]\n' "$label"; } | write_configuration)
    run driver configuration "$file"
    [ "$status" -eq 1 ]
    [[ "$output" == *'starts or ends with a space'* ]]
  done
  file=$( { minimal_configuration; printf 'runners:\n  labels: ["ownership", "gpu:large"]\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 0 ]
}

@test "a label with a comma, an empty label and a label over 256 characters are refused" {
  file=$( { minimal_configuration; printf 'runners:\n  labels: ["a,b"]\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'holds a comma'* ]]
  file=$( { minimal_configuration; printf 'runners:\n  labels: [" "]\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'a label is empty'* ]]
  long=$(printf 'x%.0s' $(seq 257))
  file=$( { minimal_configuration; printf 'runners:\n  labels: ["%s"]\n' "$long"; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'longer than 256 characters'* ]]
}

@test "the slots need a number of ephemeral slots, and persisted names are unique" {
  file=$(minimal_configuration | sed 's/ephemeral: 1/persisted: []/' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'"slots.ephemeral" is missing'* ]]
  file=$(minimal_configuration | sed 's/ephemeral: 1/ephemeral: -1/' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'cannot be negative'* ]]
  file=$(minimal_configuration | sed 's/ephemeral: 1/ephemeral: 2.5/' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'takes a whole number, such as 3, without quotation marks'* ]]
  file=$( { minimal_configuration; printf '  persisted:\n    - name: build-1\n    - name: Build-1\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'is given twice'* ]]
  file=$( { minimal_configuration; printf '  persisted:\n    - name: " build-1"\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'starts or ends with a space'* ]]
  file=$( { minimal_configuration; printf '  persisted:\n    - name: "a/b"\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'which GitHub takes in no runner name'* ]]
  file=$( { minimal_configuration; printf '  persisted:\n    - name: %038d\n' 1; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'is longer than 37 characters'* ]]
  file=$( { minimal_configuration; printf '  persisted:\n    - {}\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'"name" is missing'* ]]
}

@test "one slot of either kind is the smallest configuration" {
  file=$(minimal_configuration | sed 's/ephemeral: 1/ephemeral: 0/' | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'needs at least one slot'* ]]
  file=$( { minimal_configuration | sed 's/ephemeral: 1/ephemeral: 0/'; printf '  persisted:\n    - name: build-1\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 0 ]
}

@test "the limits take a positive number of processors and a size in IEC units" {
  file=$( { minimal_configuration; printf 'computer:\n  limits: {processors: 0}\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'must be a number above 0'* ]]
  for size in 8GB 8 -1GiB 1.5GiB GiB; do
    file=$( { minimal_configuration; printf 'computer:\n  limits: {memory: "%s"}\n' "$size"; } | write_configuration)
    run driver configuration "$file"
    [ "$status" -eq 1 ]
    [[ "$output" == *'is not a size'* ]]
  done
  file=$( { minimal_configuration; printf 'computer:\n  limits: {processors: 1.5, memory: 512MiB}\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 0 ]
  [ "$(jq -r .Computer.Limits.MemoryBytes <<<"$output")" = 536870912 ]
}

@test "the name of a built image must start with a registry host" {
  for name in tool acme/tool; do
    file=$( { minimal_configuration; printf 'cache:\n  named-images:\n    built:\n      - {name: %s, recipe: Dockerfile}\n' "$name"; } | write_configuration)
    run driver configuration "$file"
    [ "$status" -eq 1 ]
    [[ "$output" == *'must start with a registry host'* ]]
  done
  for name in docker.io/acme/tool docker.io/tool index.docker.io/acme/tool localhost:5000/tool registry.acme.internal/tool; do
    file=$( { minimal_configuration; printf 'cache:\n  named-images:\n    built:\n      - {name: %s, recipe: Dockerfile}\n' "$name"; } | write_configuration)
    run driver configuration "$file"
    [ "$status" -eq 0 ]
  done
}

@test "a built image is named without a version and needs a recipe" {
  file=$( { minimal_configuration; printf 'cache:\n  named-images:\n    built:\n      - {name: "ghcr.io/acme/tool:1", recipe: Dockerfile}\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'named without one'* ]]
  file=$( { minimal_configuration; printf 'cache:\n  named-images:\n    built:\n      - {name: ghcr.io/acme/tool}\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'"recipe" is missing'* ]]
}

@test "a fetched image names every version, one tag or one digest" {
  digest=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
  file=$( { minimal_configuration; printf 'cache:\n  named-images:\n    fetched:\n      - name: tool\n      - name: "ghcr.io/acme/tool@%s"\n' "$digest"; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 0 ]
  [ "$(jq -c '.Cache.NamedImages.Fetched' <<<"$output")" = "[{\"Name\":\"docker.io/library/tool\",\"Version\":\"\"},{\"Name\":\"ghcr.io/acme/tool\",\"Version\":\"$digest\"}]" ]
  file=$( { minimal_configuration; printf 'cache:\n  named-images:\n    fetched:\n      - name: "ghcr.io/acme/tool:1@%s"\n' "$digest"; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'give one version only'* ]]
}

@test "a registry has one login, with a username and a token file" {
  logins='cache:\n  logins:\n    - {registry: ghcr.io, username: a, token-file: t1}\n    - {registry: GHCR.io, username: b, token-file: t2}\n'
  file=$( { minimal_configuration; printf "$logins"; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'has more than one login'* ]]
  file=$( { minimal_configuration; printf 'cache:\n  logins:\n    - {registry: ghcr.io/acme, username: a, token-file: t}\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'is not a registry host'* ]]
  file=$( { minimal_configuration; printf 'cache:\n  logins:\n    - {registry: ghcr.io, username: a}\n'; } | write_configuration)
  run driver configuration "$file"
  [ "$status" -eq 1 ]
  [[ "$output" == *'"token-file" is missing'* ]]
}
