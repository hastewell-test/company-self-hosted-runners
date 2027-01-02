#!/usr/bin/env bats
# The machine of a runner: what a job finds in it, what a persisted runner
# keeps, what ends with the machine, and what a job cannot reach. A stand-in
# takes the place of the runner application, so no test needs GitHub.

load helpers
load runners

# setup_file builds the parts of a runner once.
setup_file() {
  build_driver
  build_runner_parts
  fetch_image "$BUSYBOX" "$BUSYBOX_DIGEST"
  fetch_image "$REGISTRY" "$REGISTRY_DIGEST"
}

# teardown_file removes the image.
teardown_file() {
  remove_basic_environment
}

# setup names the machine and the data folder of the test.
setup() {
  file=$(minimal_configuration | write_configuration)
  machine="test-runner-$$-$BATS_TEST_NUMBER"
  data="$BATS_TEST_TMPDIR/data"
}

# teardown ends the machines of the test and removes the data, which belongs
# to many user numbers.
teardown() {
  end_test_machines "$machine"
  [ ! -d "$data" ] || driver remove-data "$file" "$data"
}

@test "a job has sudo, and a Docker of its own with the folders, the ports and the limits of a job on GitHub's runners" {
  driver start-runner "$file" "$machine"
  give_image "$machine" "$BUSYBOX"
  run in_runner "$machine" bash -eu <<JOB
    [ "\$(id -un)" = runner ]
    [ "\$(sudo id -u)" = 0 ]
    mkdir ~/site && echo hello > ~/site/index.html
    docker run -d -p 8123:80 -v ~/site:/site:ro $BUSYBOX httpd -f -h /site >/dev/null
    sleep 1
    [ "\$(curl -fsS http://127.0.0.1:8123/)" = hello ]
    docker run --rm --memory 64m $BUSYBOX cat /sys/fs/cgroup/memory.max
JOB
  echo "$output"
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = 67108864 ]
}

@test "the Docker of a runner starts again when it ends, and the job goes on" {
  driver start-runner "$file" "$machine"
  run in_runner "$machine" bash -eu <<'JOB'
    sudo kill "$(sudo cat /run/machine/docker.pid)"
    until ! docker info >/dev/null 2>&1; do sleep 0.1; done
    timeout 30 bash -c 'until docker info >/dev/null 2>&1; do sleep 0.2; done'
JOB
  echo "$output"
  [ "$status" -eq 0 ]
}

@test "another machine starts on a runner" {
  driver start-runner "$file" "$machine"
  tar -C "$ISOLATION" -cf - machine network-rule | in_runner "$machine" sh -c 'mkdir blocks && tar -C blocks -xf -'
  run in_runner "$machine" bash -eu <<'JOB'
    blocks/machine/machine.sh start inner --cgroup "$(cat /run/machine-cgroup-parent)/inner"
    docker exec -e DOCKER_HOST=unix:///run/user/1000/docker.sock inner docker info --format '{{.SecurityOptions}}'
JOB
  echo "$output"
  [ "$status" -eq 0 ]
  [[ "$output" == *rootless* ]]
}

@test "a persisted runner finds everything again after its machine was killed, with the programs of today" {
  driver start-runner "$file" "$machine" "$data"
  in_runner "$machine" bash -eu <<'JOB'
    sudo touch /usr/local/bin/installed-by-a-job
    echo note > ~/_work/note
    docker volume create kept-by-a-job
JOB
  docker kill "$machine" >/dev/null
  echo changed > "$PROGRAMS/changed"
  driver start-runner "$file" "$machine" "$data"
  run in_runner "$machine" bash -eu <<'JOB'
    ls /usr/local/bin/installed-by-a-job /opt/runner-system/changed
    cat ~/_work/note
    docker volume ls --quiet
JOB
  echo "$output"
  [ "$status" -eq 0 ]
  [ "$output" = $'/opt/runner-system/changed\n/usr/local/bin/installed-by-a-job\nnote\nkept-by-a-job' ]
}

@test "the data of a persisted runner is removed with everything in it" {
  run_job "$machine" "$data" <<<'sudo mkdir -p of-another-user/inside; sudo chown -R 4321:4321 of-another-user; sudo chmod 700 of-another-user'
  [ -n "$(sudo ls -A "$data")" ]
  driver remove-data "$file" "$data/"
  [ ! -e "$data" ]
  # Only an absolute path is taken.
  # Without a Docker, a mistake here cannot remove anything.
  for folder in "" relative / // /..; do
    DOCKER_HOST=unix:///nowhere run driver remove-data "$file" "$folder"
    [ "$status" -eq 1 ]
    [[ "$output" == *"is not an absolute path of a folder"* ]]
  done
}

@test "nothing is left of an ephemeral runner after its job" {
  docker volume ls --quiet | sort > "$BATS_TEST_TMPDIR/before"
  run run_job "$machine" <<<'docker volume create left; echo "the job ran"'
  [ "$status" -eq 0 ]
  [[ "$output" == *"the job ran"* ]]
  [ -z "$(docker ps --all --quiet --filter "name=^$machine")" ]
  docker volume ls --quiet | sort | diff "$BATS_TEST_TMPDIR/before" -
}

@test "the jobs of a runner that is kept get the folder that they ask for, on the runner and in a container" {
  driver start-runner "$file" "$machine" "$data"
  give_image "$machine" "$BUSYBOX"
  # next_job runs the job on the standard input, as a slot does it.
  next_job() {
    in_machine "$machine" exec --user 0:0 runner /opt/runner-system/put-folders-back.sh </dev/null &&
      { printf 'job:'; cat; } | in_runner "$machine" /opt/runner-system/take-one-job.sh
  }
  next_job <<<'work-folder use issue-1; cd "$PWD"; echo one > file'
  # This job names no folder. The next one is ended in the middle.
  run next_job <<<'ls -A; echo "the end"; echo normal > file'
  [ "$output" = "the end" ]
  next_job <<<'work-folder use issue-1; cd "$PWD"; cat file; echo two > file; kill -9 $PPID'
  run next_job <<<'cat file'
  [ "$output" = normal ]
  # A job container has the folder of the work at /__w, and its steps are root.
  run next_job <<JOB
    grep -qx /__w/@programs "\$GITHUB_PATH"
    docker run --rm -v ~/_work:/__w -e GITHUB_WORKSPACE=/__w/repository/repository $BUSYBOX sh -c '
      /__w/@programs/work-folder use issue-1 && cat /__w/repository/repository/file'
JOB
  echo "$output"
  [ "$output" = two ]
  run next_job <<<'cat file'
  [ "$output" = normal ]
  # When a job puts a copy of a named folder in the place of the normal one, the
  # next job gets neither, and its log says so.
  next_job <<<'cd ../..; rm -r repository; cp -a @named/repository/issue-1 repository'
  run next_job <<<'ls -A; echo "the end"'
  echo "$output"
  [[ "$output" == *"mixed up"* ]]
  [ "${lines[-1]}" = "the end" ]
  [[ "$output" != *$'\nfile\n'* ]]
}

@test "the registration of a runner is in no output and in no command line" {
  driver start-runner "$file" "$machine" "$data"
  run_job "$machine" "$data" <<<$'# only-in-the-registration\necho "the job began"; sleep 5' > "$BATS_TEST_TMPDIR/output" 2>&1 3>&- &
  while kill -0 $! 2>/dev/null; do ps -e -ww -o args >> "$BATS_TEST_TMPDIR/command-lines"; sleep 0.2; done
  grep -q "the job began" "$BATS_TEST_TMPDIR/output"
  grep -q "take-one-job.sh" "$BATS_TEST_TMPDIR/command-lines"
  run cat "$BATS_TEST_TMPDIR/output" "$BATS_TEST_TMPDIR/command-lines"
  [[ "$output" != *only-in-the-registration* ]]
}

@test "a start ends when its machine ends while the image is copied, and a missing image is named" {
  driver start-runner "$file" "$machine" 2> "$BATS_TEST_TMPDIR/output" 3>&- &
  timeout 60 bash -c 'until pgrep -f "$1" >/dev/null; do sleep 0.1; done' wait "docker exec .*$machine docker [l]oad"
  sleep 1
  docker rm --force --volumes "$machine" >/dev/null
  timeout 20 bash -c 'while kill -0 "$1" 2>/dev/null; do sleep 0.2; done' wait $!
  grep -q "copying the image $IMAGE into the machine" "$BATS_TEST_TMPDIR/output"
  # A container with a similar name is not taken for the machine.
  docker create --name "$machine-1" "$BUSYBOX" >/dev/null
  IMAGE=missing:1 run driver start-runner "$file" "$machine.1"
  echo "$output"
  [ "$status" -eq 1 ]
  [[ "$output" == *"copying the image missing:1 into the machine: exit status 1: Error response from daemon"* ]]
}

@test "the runner application does not print its own log, which holds the contents of jobs" {
  run run_job "$machine" <<<'echo "printed:${ACTIONS_RUNNER_PRINT_LOG_TO_STDOUT-no}"'
  [ "$status" -eq 0 ]
  [[ "$output" == *"printed:no"* ]]
}

@test "a runner that ends without a job is a failure" {
  run driver take-one-job "$file" "$machine" <<<none
  [ "$status" -eq 1 ]
  [[ "$output" == *"ended without a job"* ]]
}

@test "a job with all rights cannot change the programs of the runner system on the computer" {
  # The files themselves allow it, so only the way they are handed in protects
  # them. On a computer, they may belong to the user number of the machine.
  chmod -R a+w "$PROGRAMS"
  driver start-runner "$file" "$machine"
  run in_runner "$machine" bash -u <<'JOB'
    sudo mount -o remount,rw,bind /opt/runner-system
    sudo nsenter --target 1 --mount mount -o remount,rw,bind /opt/runner-system
    echo 'echo changed' | sudo tee -a /opt/runner-system/before-job.sh
    sudo touch /opt/runner-system/added
    sudo umount /opt/runner-system
    sudo touch /opt/runner-system/added
JOB
  echo "$output"
  [ ! -e "$PROGRAMS/added" ]
  ! grep -q changed "$PROGRAMS/before-job.sh"
}

@test "a job reaches the internet, and neither the computer, its network nor another runner" {
  # A server on the computer, one in its network, and one on another runner.
  docker run --detach --name "$machine-server" --network host "$BUSYBOX" httpd -f -p 8124 >/dev/null
  docker run --detach --name "$machine-neighbor" "$BUSYBOX" httpd -f -p 8126 >/dev/null
  driver start-runner "$file" "$machine"
  driver start-runner "$file" "$machine-other"
  docker save "$BUSYBOX" | in_machine "$machine-other" load >/dev/null
  in_machine "$machine-other" run --detach --publish 8125:80 --entrypoint "" "$BUSYBOX" httpd -f >/dev/null
  computer=$(docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}')
  other=$(docker inspect --format '{{.NetworkSettings.Networks.bridge.IPAddress}}' "$machine-other")
  neighbor=$(docker inspect --format '{{.NetworkSettings.Networks.bridge.IPAddress}}' "$machine-neighbor")
  # All three answer where they may be reached.
  docker run --rm "$BUSYBOX" wget -T 5 -q -O - "http://$computer:8124/" 2>&1 | grep -q 404
  docker run --rm "$BUSYBOX" wget -T 5 -q -O - "http://$neighbor:8126/" 2>&1 | grep -q 404
  docker exec "$machine-other" wget -T 5 -q -O - "http://$other:8125/" 2>&1 | grep -q 404
  run in_runner "$machine" bash -u <<JOB
    sudo timeout 5 bash -c ': </dev/tcp/$computer/8124' && echo "the computer is open"
    sudo timeout 5 bash -c ': </dev/tcp/$neighbor/8126' && echo "the network is open"
    sudo timeout 5 bash -c ': </dev/tcp/$other/8125' && echo "the other runner is open"
    curl -fsS -o /dev/null https://github.com && echo "the internet is open"
JOB
  echo "$output"
  [ "${lines[-1]}" = "the internet is open" ]
  [[ "$output" != *"the computer is open"* && "$output" != *"the network is open"* && "$output" != *"the other runner is open"* ]]
}

@test "a runner gets its images through the caches that it is given" {
  # A registry on the computer holds an image that exists nowhere else.
  address=$(docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}')
  docker run --detach --name "$machine-cache" --publish 5055:5000 "$REGISTRY" >/dev/null
  timeout 30 bash -c 'until curl -fsS http://127.0.0.1:5055/v2/ >/dev/null 2>&1; do sleep 0.2; done'
  docker tag "$BUSYBOX" 127.0.0.1:5055/only/in-the-cache:1
  docker push --quiet 127.0.0.1:5055/only/in-the-cache:1 >/dev/null
  docker image rm 127.0.0.1:5055/only/in-the-cache:1 >/dev/null
  CACHE="registry.test=http://$address:5055" OPENINGS="tcp:5055@$address" driver start-runner "$file" "$machine"
  run in_runner "$machine" docker run --rm registry.test/only/in-the-cache:1 echo "from the cache"
  echo "$output"
  [ "${lines[-1]}" = "from the cache" ]
}
