#!/usr/bin/env bash
# investigation test 24, part T30 (ways W3 and W5b, a rootless Docker daemon).
#
# W5b: a rootless daemon in a SECOND container, used from a normal dev container
#      that holds only the docker client. Tried with --privileged and then with
#      only the smaller grants that the image describes (seccomp and AppArmor off,
#      unmasked system paths, the device /dev/net/tun).
# W3:  a rootless daemon INSIDE the dev container itself.
#
# It shows whether the rule of Ubuntu 24.04 about unprivileged user namespaces
# stops a rootless daemon on a runner of GitHub, which grants are enough, and how
# bind mounts, owners of files and ports behave. T35 is measured here too.
#
# The runner label is given from the matrix, so the answer is tied to the Ubuntu
# version of the runner. The research expects a difference between 22.04 and 24.04.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
marker_setup
docker pull -q "$ROOTLESS_IMAGE" >/dev/null 2>&1 || echo "could not pull $ROOTLESS_IMAGE"
# A small image with the docker client for the dev container side of W5b.
CLI_IMAGE=${CLI_IMAGE:-docker:cli}
docker pull -q "$CLI_IMAGE" >/dev/null 2>&1 || CLI_IMAGE="$DIND_IMAGE"
seed_work "$WORK_ROOT"

GRANTS_SMALL=( --security-opt seccomp=unconfined --security-opt apparmor=unconfined --security-opt systempaths=unconfined --device /dev/net/tun )

# ---- W5b: rootless daemon in a second container ----
# w5b <tag> <extra docker run args for the second container...>
w5b() {
  local tag=$1; shift
  local d="inv24-rootless-$tag"
  docker rm -fv "$d" >/dev/null 2>&1 || true
  docker network inspect "$NET" >/dev/null 2>&1 || docker network create "$NET" >/dev/null
  log "W5b [$tag]: start docker:dind-rootless as a second container ($*)"
  local s; s=$(now)
  if ! docker run -d --name "$d" --network "$NET" -e DOCKER_TLS_CERTDIR= \
        -v "$WORK_ROOT:/work" "$@" "$ROOTLESS_IMAGE" \
        dockerd-entrypoint.sh --host=tcp://0.0.0.0:2375 >/tmp/t30-$tag.err 2>&1; then
    echo "RESULT T30 W5b-$tag start=FAILED | $(tail -n 4 /tmp/t30-$tag.err | tr '\n' ' ' | cut -c1-400)"; return
  fi
  # wait for the rootless daemon to answer, through the client of a helper container on the same network.
  local ready=no i
  for i in $(seq 1 120); do
    if docker run --rm --network "$NET" -e DOCKER_HOST=tcp://$d:2375 "$CLI_IMAGE" docker info >/dev/null 2>&1; then ready=yes; break; fi
    docker ps --filter "name=$d" --filter status=running -q | grep -q . || break
    sleep 0.5
  done
  if [ "$ready" != yes ]; then
    echo "RESULT T30 W5b-$tag inner-ready=NO (T35) | daemon log: $(docker logs "$d" 2>&1 | grep -iE 'error|denied|permission|userns|namespace|apparmor|seccomp|operation not permitted' | tail -n 4 | tr '\n' ' ' | cut -c1-500)"
    docker rm -fv "$d" >/dev/null 2>&1; return
  fi
  echo "RESULT T30 W5b-$tag inner-ready after $(elapsed "$s")s (T35)"
  local dh="-e DOCKER_HOST=tcp://$d:2375"
  # the client runs in a separate normal container; the working folder is mounted
  # into the SECOND container (the daemon host), as the research says bind mounts must be.
  docker save "$SMALL_IMAGE" | docker run -i --rm --network "$NET" $dh "$CLI_IMAGE" docker load >/dev/null 2>&1 || true
  echo "RESULT T30 W5b-$tag inner-engine: $(docker run --rm --network "$NET" $dh "$CLI_IMAGE" docker info --format 'engine={{.ServerVersion}} storage={{.Driver}} security={{json .SecurityOptions}}' 2>&1 | cut -c1-500)"
  inner_use "T30-W5b-$tag" /work docker run --rm --network "$NET" $dh -v "$WORK_ROOT:/work" "$CLI_IMAGE" docker
  timed "T30 W5b-$tag pull ${USUAL_IMAGE}" docker run --rm --network "$NET" $dh "$CLI_IMAGE" docker pull -q "$USUAL_IMAGE"
  probe "T30 W5b-$tag inner-container" docker run --rm --network "$NET" $dh "$CLI_IMAGE" docker run --rm --privileged "$SMALL_IMAGE"
  docker rm -fv "$d" >/dev/null 2>&1 || true
}

# ---- W3: rootless daemon inside the dev container itself ----
# The image docker:dind-rootless carries the rootless daemon and the client. Here
# the daemon runs inside the same container, which stands for the dev container.
# It listens on a tcp port, so the client in the same container reaches it with a
# plain DOCKER_HOST, without the socket of the rootless user.
w3() {
  local tag=$1; shift
  local c="inv24-w3-$tag"
  docker rm -fv "$c" >/dev/null 2>&1 || true
  log "W3 [$tag]: a rootless daemon INSIDE the dev container ($*)"
  local s; s=$(now)
  if ! docker run -d --name "$c" -e DOCKER_TLS_CERTDIR= -v "$WORK_ROOT:/work" "$@" "$ROOTLESS_IMAGE" \
        dockerd-entrypoint.sh --host=tcp://127.0.0.1:2375 >/tmp/t30-w3-$tag.err 2>&1; then
    echo "RESULT T30 W3-$tag start=FAILED | $(tail -n 4 /tmp/t30-w3-$tag.err | tr '\n' ' ' | cut -c1-400)"; return
  fi
  local din=( docker exec -e DOCKER_HOST=tcp://127.0.0.1:2375 "$c" docker )
  if wait_inner 90 "${din[@]}"; then echo "RESULT T30 W3-$tag inner-ready after $(elapsed "$s")s (T35)"; else
    echo "RESULT T30 W3-$tag inner-ready=NO (T35) | log: $(docker logs "$c" 2>&1 | grep -iE 'error|denied|permission|userns|namespace|apparmor|seccomp|operation not permitted|not running' | tail -n 4 | tr '\n' ' ' | cut -c1-500)"
    docker rm -fv "$c" >/dev/null 2>&1; return
  fi
  docker save "$SMALL_IMAGE" | docker exec -i -e DOCKER_HOST=tcp://127.0.0.1:2375 "$c" docker load >/dev/null 2>&1 || true
  echo "RESULT T30 W3-$tag inner-engine: $("${din[@]}" info --format 'engine={{.ServerVersion}} storage={{.Driver}} rootless={{json .SecurityOptions}}' 2>&1 | cut -c1-500)"
  inner_use "T30-W3-$tag" /work "${din[@]}"
  timed "T30 W3-$tag pull ${USUAL_IMAGE}" "${din[@]}" pull -q "$USUAL_IMAGE"
  probe "T30 W3-$tag inner-container" "${din[@]}" run --rm --privileged "$SMALL_IMAGE"
  docker rm -fv "$c" >/dev/null 2>&1 || true
}

w5b privileged --privileged
w5b smaller-grants "${GRANTS_SMALL[@]}"
w3  privileged --privileged
w3  smaller-grants "${GRANTS_SMALL[@]}"

# If a rootless way failed, show the kernel setting that the research named, and
# confirm the cause: relax it with sudo and try the second container once more.
log "the kernel setting for unprivileged user namespaces, and a retry after relaxing it"
for k in kernel.apparmor_restrict_unprivileged_userns kernel.apparmor_restrict_unprivileged_unconfined; do
  echo "  $k = $(sysctl -n "$k" 2>/dev/null || echo '(not there)')"
done
RELAXED=no
if [ "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns 2>/dev/null || echo 0)" = "1" ]; then
  sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0 >/dev/null 2>&1 && RELAXED=yes
fi
echo "RESULT T30 relaxed-the-userns-setting=$RELAXED"
[ "$RELAXED" = yes ] && w5b after-relaxing-userns --privileged

docker network rm "$NET" >/dev/null 2>&1 || true
echo "T30 done"
