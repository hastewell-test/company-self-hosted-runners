#!/usr/bin/env bats
# The commands of a person, with the image of the runner system and the real
# GitHub: what runs on the computer, what stays, and what is gone.

load helpers
load github
load runners
load commands

# setup_file builds the image once.
setup_file() {
  require_github
  build_driver
  build_system
}

# teardown_file removes the image.
teardown_file() {
  docker image rm --force "$SYSTEM_IMAGE" >/dev/null
}

# setup names the persisted runner of the test and the second runner system, and
# keeps what Docker has before the test.
setup() {
  slot="commands-${GITHUB_RUN_ID:-local}-$(processor)-$BATS_TEST_NUMBER"
  second=second-system
  before=$(everything_of_docker)
}

# teardown ends both runner systems, also after a failure.
teardown() {
  for name in runner-system "$second"; do
    runner_system logs --name "$name" 2>/dev/null || true
    runner_system stop --force --name "$name" || true
    runner_system remove --name "$name" || true
  done
}

# everything_of_docker lists what Docker has besides the images.
everything_of_docker() {
  docker ps --all --quiet
  docker volume ls --quiet
  docker network ls --quiet
}

# configure_slots <ephemeral> writes a configuration with so many ephemeral slots
# and the persisted runner, followed by the lines of its standard input.
configure_slots() {
  { printf 'slots:\n  ephemeral: %s\n  persisted:\n    - name: %s\n' "$1" "$slot"; cat; } | configure
}

# on_github prints how many runners with the label of the persisted runner GitHub
# lists.
on_github() {
  driver runners-on-github "$configuration_folder/configuration.yaml" |
    jq --arg label "runner:$slot" '[.[] | select(any(.labels[]; .name == $label))] | length'
}

@test "a start offers the runners from one outer machine, and after a stop and a removal nothing is left" {
  configure_slots 1 </dev/null
  run runner_system start
  [ "$status" -eq 0 ]
  [[ "$output" == *"runs and offers 1 ephemeral runner"*"\"$slot\""* ]]
  wait_for_runners runner-system 2
  [ "$(docker ps --all --format '{{.Names}}')" = runner-system ]
  [ "$(in_system runner-system ps --format '{{.Names}}' | sort | tr '\n' ' ')" = "ephemeral-1 persisted-$slot runner-system " ]
  [ "$(on_github)" = 1 ]
  run runner_system start
  [ "$status" -eq 0 ]
  [[ "$output" == *"runs already"* ]]
  run runner_system remove
  [ "$status" -eq 1 ]
  [[ "$output" == *"stop it first"* ]]
  in_runner_of runner-system "persisted-$slot" touch kept

  run runner_system stop
  [ "$status" -eq 0 ]
  [[ "$output" == *"has stopped"* ]]
  [ "$(on_github)" = 0 ]
  [ -z "$(docker ps --all --quiet)" ]

  runner_system start
  wait_for_runners runner-system 2
  in_runner_of runner-system "persisted-$slot" ls kept
  runner_system reset "$slot"
  wait_for_runners runner-system 3
  in_runner_of runner-system "persisted-$slot" sh -c '[ ! -e ~/kept ]'

  runner_system stop
  runner_system remove
  [ "$(everything_of_docker)" = "$before" ]
}

@test "a start after a hard stop ends what is left, and a persisted runner has its files" {
  configure_slots 1 </dev/null
  runner_system start
  wait_for_runners runner-system 2
  in_runner_of runner-system "persisted-$slot" touch kept
  docker kill runner-system >/dev/null
  run runner_system reset "$slot"
  [ "$status" -eq 1 ]
  [[ "$output" == *"does not run"* ]]
  runner_system start
  wait_for_runners runner-system 2
  in_runner_of runner-system "persisted-$slot" ls kept
  [ "$(on_github)" = 1 ]
}

@test "the runner system starts again when its own program ends, and ends the machines that it left" {
  configure_slots 1 </dev/null
  runner_system start
  wait_for_runners runner-system 2
  first=$(in_system runner-system inspect --format '{{.Id}}' ephemeral-1)
  docker exec runner-system pkill -KILL -f 'runner-system/runner-system keep'
  wait_for_runners runner-system 4
  [ "$(in_system runner-system inspect --format '{{.Id}}' ephemeral-1)" != "$first" ]
  [ "$(on_github)" = 1 ]
}

@test "a start that fails says why and leaves nothing running" {
  configure_slots 0 </dev/null
  sed -i 's/client-id: .*/client-id: Iv23liUnknown/' "$configuration_folder/configuration.yaml"
  run runner_system start
  [ "$status" -eq 1 ]
  [[ "$output" == *"finding the installation of the app"* ]]
  [ -z "$(docker ps --all --quiet)" ]
  sed -i 's/slots:/slot:/' "$configuration_folder/configuration.yaml"
  run runner_system start
  [ "$status" -eq 1 ]
  [[ "$output" == *slot* ]]
}

@test "of two starts at the same time, one starts the runner system and the other one says so" {
  configure_slots 0 </dev/null
  runner_system start >"$BATS_TEST_TMPDIR/first" 2>&1 3>&- &
  first=$!
  run runner_system start
  second_status=$status
  first_status=0
  wait "$first" || first_status=$?
  cat "$BATS_TEST_TMPDIR/first"
  echo "$output"
  [ $((first_status + second_status)) -le 1 ]
  wait_for_runners runner-system 1
  [ "$(docker ps --all --format '{{.Names}}')" = runner-system ]
}

@test "a second runner system has its own place, and a runner reaches neither it, nor the computer, nor the runner system around it" {
  configure_slots 1 </dev/null
  runner_system start
  slot="$slot-second"
  configure_slots 0 </dev/null
  runner_system start --name "$second"
  wait_for_runners runner-system 2
  wait_for_runners "$second" 1

  # A server on the computer, one in the second outer machine, and one in the first.
  docker run --detach --name on-the-computer --publish 8123:80 "$BUSYBOX@$BUSYBOX_DIGEST" httpd -f -h /etc
  in_system "$second" run --detach --name in-the-second --publish 8124:80 "$BUSYBOX@$BUSYBOX_DIGEST" httpd -f -h /etc
  in_system runner-system run --detach --name in-the-first --publish 8125:80 "$BUSYBOX@$BUSYBOX_DIGEST" httpd -f -h /etc
  computer=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
  gateway=$(docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}')
  first_address=$(docker inspect --format '{{.NetworkSettings.Networks.bridge.IPAddress}}' runner-system)
  second_address=$(docker inspect --format '{{.NetworkSettings.Networks.bridge.IPAddress}}' "$second")
  inner=$(in_system runner-system inspect --format '{{.NetworkSettings.Networks.bridge.IPAddress}}' in-the-first)
  # Every server answers on its own level.
  curl -fsS --max-time 5 --output /dev/null "http://$computer:8123/passwd" --output /dev/null "http://$gateway:8123/passwd"
  docker exec "$second" wget -qO /dev/null "http://$second_address:8124/passwd"
  docker exec runner-system wget -qO /dev/null "http://$first_address:8125/passwd"
  in_system runner-system exec in-the-first wget -qO /dev/null "http://$inner/passwd"
  reached() { in_runner_of runner-system ephemeral-1 curl -sS --max-time 5 --output /dev/null "http://$1"; }
  in_runner_of runner-system ephemeral-1 curl -fsS --max-time 20 --output /dev/null https://api.github.com/zen
  for address in "$computer:8123" "$gateway:8123" "$second_address:8124" "$first_address:8125" "$inner:80"; do
    echo "trying $address"
    run reached "$address"
    # 7 is a refused connection, and 28 is none within the time.
    [ "$status" -eq 7 ] || [ "$status" -eq 28 ]
  done

  # The end of one leaves the other one as it was.
  runner_system stop
  docker rm --force on-the-computer
  in_runner_of "$second" "persisted-$slot" true
  [ "$(on_github)" = 1 ]
}

@test "the key of the app lies on no disk, and no runner finds it or the place of the runner system" {
  configure_slots 1 </dev/null
  runner_system start
  wait_for_runners runner-system 2
  part=$(sed -n 3p "$configuration_folder/app-key.pem")
  volume=$(docker volume inspect --format '{{.Mountpoint}}' runner-system)
  fails sudo grep -rqF "$part" "$volume"
  docker export runner-system | fails grep -qaF "$part"
  docker inspect runner-system | fails grep -qF "$part"
  in_system runner-system logs runner-system 2>&1 | fails grep -qF "$part"
  # It is in the memory of the outer machine, so the search above could have found it.
  docker exec runner-system grep -rqF "$part" /dev/shm
  fails in_runner_of runner-system ephemeral-1 sudo grep -rqsF "$part" /dev/shm /run /opt /var/lib /home
  in_runner_of runner-system ephemeral-1 sudo sh -c '[ ! -e /var/lib/runner-system ] && ! touch /opt/runner-system/file'
}

@test "the limits hold for the outer machine with everything in it" {
  configure_slots 1 <<'YAML'
computer:
  limits:
    processors: 1.5
    memory: 3GiB
YAML
  runner_system start
  wait_for_runners runner-system 2
  [ "$(docker inspect --format '{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}} {{.HostConfig.MemorySwap}}' runner-system)" = "1500000000 3221225472 3221225472" ]
  # Four busy programs on a runner get one and a half processors together.
  in_runner_of runner-system ephemeral-1 sh -c 'for n in 1 2 3 4; do timeout 20 sh -c "while :; do :; done" & done; wait' 3>&- &
  sleep 5
  used() { docker exec runner-system awk '/^usage_usec/ { print $2 }' /sys/fs/cgroup/cpu.stat; }
  start=$(used)
  sleep 10
  hundredths=$((($(used) - start) / 100000))
  echo "$hundredths hundredths of a processor"
  [ "$hundredths" -ge 120 ]
  [ "$hundredths" -le 165 ]
  # A limit that the computer cannot give stops the start.
  runner_system stop
  sed -i 's/processors: 1.5/processors: 5000/' "$configuration_folder/configuration.yaml"
  run runner_system start
  [ "$status" -eq 1 ]
  [[ "$output" == *"setting the limits"* ]]
  [ -z "$(docker ps --all --quiet)" ]
}

@test "a command never touches a container or a volume of somebody else with the name of a runner system" {
  configure_slots 0 </dev/null
  docker run --detach --name "$second" "$BUSYBOX@$BUSYBOX_DIGEST" sleep 300
  for command in start stop "stop --force" remove logs; do
    run runner_system $command --name "$second"
    [ "$status" -eq 1 ]
    [[ "$output" == *"is not a runner system"* ]]
  done
  [ "$(docker inspect --format '{{.State.Running}}' "$second")" = true ]
  docker rm --force "$second"
  docker volume create "$second"
  run runner_system start --name "$second"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is not of a runner system"* ]]
  runner_system remove --name "$second"
  docker volume inspect "$second" >/dev/null
  docker volume rm "$second"
}
