# Shared steps of the tests that start the machine of a runner. They need
# ISOLATION, the folder with the files of company-isolation-blocks.

# The images that the tests use.
BUSYBOX=busybox:1.37.0
REGISTRY=registry:3.0.0

# build_runner_parts builds what every runner is made of, and sets the
# variables that the driver reads. The image holds the stand-in for the runner
# application, unless the first argument is "real".
build_runner_parts() {
  : "${ISOLATION:?the tests of the runners need ISOLATION, the folder with the files of company-isolation-blocks}"
  export PROGRAMS="$BATS_FILE_TMPDIR/programs"
  install -d "$PROGRAMS"
  install -m 755 "$(repository_root)"/inside-a-runner/*.sh "$PROGRAMS"
  (cd "$(repository_root)" && CGO_ENABLED=0 go build -o "$PROGRAMS/work-folder" ./cmd/work-folder)
  # On a runner, the files belong to nobody that it knows.
  chmod 755 "$PROGRAMS/work-folder"
  build_basic_environment
  [ "${1:-}" != real ] || return 0
  docker build --quiet --tag "$IMAGE" --build-arg BASIC_ENVIRONMENT="$IMAGE" "$(repository_root)/tests/stand-in-application" >/dev/null
}

# in_machine <machine> <arguments of docker...> runs a docker command in the
# Docker of a machine.
in_machine() {
  local machine=$1
  shift
  docker exec -i -e DOCKER_HOST=unix:///run/user/1000/docker.sock "$machine" docker "$@"
}

# in_runner <machine> <command...> runs a command in the container of a runner
# as its user.
in_runner() {
  local machine=$1
  shift
  in_machine "$machine" exec -i -u runner runner "$@"
}

# run_job <machine> [data folder] runs the job on the standard input on a
# runner, and ends the machine.
run_job() {
  { printf 'job:'; cat; } | driver take-one-job "$file" "$@"
}

# give_image <machine> <image> copies an image of the computer into the Docker
# of a runner.
give_image() {
  docker image inspect "$2" >/dev/null 2>&1 || docker pull --quiet "$2" >/dev/null
  docker save "$2" | in_runner "$1" docker load >/dev/null
}

# end_test_machines ends every machine whose name starts with the argument.
end_test_machines() {
  local machine
  for machine in $(docker ps --all --quiet --filter "name=^$1"); do docker rm --force --volumes "$machine" >/dev/null; done
}
