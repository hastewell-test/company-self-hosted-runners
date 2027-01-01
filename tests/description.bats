#!/usr/bin/env bats
# The description of the runners: the labels that the runner system makes,
# the free labels, the default labels of GitHub, and the runner group.

load helpers

setup_file() {
  build_driver
}

processor() {
  case "$(uname -m)" in
    x86_64) echo x64 ;;
    aarch64) echo arm64 ;;
  esac
}

@test "an ephemeral runner carries owner, kind and processor, then the free labels" {
  file=$( { minimal_configuration; printf 'runners:\n  owner: octocat\n  labels: [large-disk, gpu]\n'; } | write_configuration)
  run driver describe "$file" ephemeral
  [ "$status" -eq 0 ]
  [ "$(jq -c .Labels <<<"$output")" = "[\"owner:octocat\",\"kind:ephemeral\",\"processor:$(processor)\",\"large-disk\",\"gpu\"]" ]
  [ "$(jq -r .RunnerGroup <<<"$output")" = Default ]
  [ "$(jq -r .GitHubDefaultLabels <<<"$output")" = false ]
}

@test "a persisted runner also carries its own label" {
  file=$( { minimal_configuration; printf '  persisted:\n    - name: build-1\n'; } | write_configuration)
  run driver describe "$file" persisted build-1
  [ "$status" -eq 0 ]
  [ "$(jq -c .Labels <<<"$output")" = "[\"kind:persisted\",\"processor:$(processor)\",\"runner:build-1\"]" ]
}

@test "without an owner, no owner label is made" {
  file=$(minimal_configuration | write_configuration)
  run driver describe "$file" ephemeral
  [ "$status" -eq 0 ]
  [ "$(jq -c .Labels <<<"$output")" = "[\"kind:ephemeral\",\"processor:$(processor)\"]" ]
}

@test "the default labels of GitHub are asked for by the setting" {
  file=$( { minimal_configuration; printf 'runners:\n  github-default-labels: true\n'; } | write_configuration)
  run driver describe "$file" ephemeral
  [ "$status" -eq 0 ]
  [ "$(jq -r .GitHubDefaultLabels <<<"$output")" = true ]
  [ "$(jq -r .GitHubProcessorLabel <<<"$output")" = "$(processor | tr a-z A-Z)" ]
}

@test "at a repository, the runners have no runner group" {
  file=$(minimal_configuration | sed 's#organization: acme#repository: acme/tools#' | write_configuration)
  run driver describe "$file" ephemeral
  [ "$status" -eq 0 ]
  [ "$(jq -r .RunnerGroup <<<"$output")" = "" ]
}
