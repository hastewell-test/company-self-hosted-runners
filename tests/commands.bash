# Shared steps of the tests that run the image of the runner system on this
# computer, as a person does. The runner system talks to the real GitHub.

# build_system builds the image as $SYSTEM_IMAGE, and makes the folder of the
# configuration, $configuration_folder, with the key in it.
build_system() {
  : "${ISOLATION:?the tests of the commands need ISOLATION, the folder with the files of company-isolation-blocks}"
  export SYSTEM_IMAGE="runner-system:test-$$" configuration_folder="$BATS_FILE_TMPDIR/configuration"
  "$(repository_root)/images/build.sh" "$SYSTEM_IMAGE" >/dev/null
  mkdir "$configuration_folder"
  cp "$TEST_APP_KEY_FILE" "$configuration_folder/app-key.pem"
}

# configure writes the configuration file, followed by the lines of its standard
# input.
configure() {
  TEST_APP_KEY_FILE=app-key.pem github_configuration >"$configuration_folder/configuration.yaml"
}

# runner_system <command...> runs a command as the README names it.
runner_system() {
  docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v "$configuration_folder:/configuration" "$SYSTEM_IMAGE" "$@"
}

# in_system <runner system> <arguments of docker...> runs a docker command in the
# outer machine of a runner system.
in_system() {
  in_machine "$@"
}

# in_runner_of <runner system> <machine> <command...> runs a command on a runner of
# a runner system, as the user of its jobs.
in_runner_of() {
  local system=$1 machine=$2
  shift 2
  in_system "$system" exec -i -e DOCKER_HOST=unix:///run/user/1000/docker.sock "$machine" docker exec -i -u runner runner "$@"
}

# wait_for_runners <runner system> <number> waits until so many runners have begun
# to wait for a job since the start.
wait_for_runners() {
  timeout 200 bash -c 'until [ "$(docker exec -e DOCKER_HOST=unix:///run/user/1000/docker.sock "$1" docker logs runner-system 2>&1 | grep -c "waits for a job")" -ge "$2" ]; do sleep 1; done' wait "$1" "$2"
}
