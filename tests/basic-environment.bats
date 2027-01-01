#!/usr/bin/env bats
# The basic environment: GitHub's small runner image, with what the runner
# system and the jobs rely on.

load helpers

setup_file() {
  export IMAGE="basic-environment:test-$$"
  docker build --quiet --tag "$IMAGE" "$(repository_root)/images/basic-environment" >/dev/null
}

teardown_file() {
  docker image rm --force "$IMAGE" >/dev/null 2>&1 || true
}

in_image() {
  docker run --rm --entrypoint "" "$IMAGE" "$@"
}

@test "a job runs as the user runner, who may use sudo without a password" {
  run in_image id -u
  [ "$output" = 1001 ]
  run in_image id -un
  [ "$output" = runner ]
  run in_image sudo -n true
  [ "$status" -eq 0 ]
}

@test "the runner application and its configuration step are in the home folder" {
  run in_image test -x /home/runner/run.sh
  [ "$status" -eq 0 ]
  run in_image test -x /home/runner/config.sh
  [ "$status" -eq 0 ]
}

@test "the programs that jobs need to run and to use Docker are there" {
  for program in docker git tar gzip curl jq unzip; do
    run in_image sh -c "command -v $program"
    [ "$status" -eq 0 ] || { echo "missing: $program"; false; }
  done
  run in_image docker buildx version
  [ "$status" -eq 0 ]
}

@test "git is new enough for the checkout action" {
  run in_image git version
  version=${output#git version }
  printf '%s\n%s\n' 2.18 "$version" | sort -V -C
}
