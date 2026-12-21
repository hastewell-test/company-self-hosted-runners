#!/usr/bin/env bash
# investigation test 24, part T11 (the Linux part) + S17-T9 (second half).
#
# T11: a container that runs its own Docker, started on the machine of the job,
# in the candidate ways. The runner of GitHub stands for a Linux machine with
# Docker Engine. The container here stands for a runner of the runner system,
# which is itself a container with its own Docker. Inside it an image is built
# and a container is run.
#
# S17-T9 second half: which image store the Docker inside such a container uses.
#
# T35 is measured here too for the ways of this file: the time until the inner
# Docker answers, and the time to pull a usual image, with and without a
# pull-through cache in front of Docker Hub.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
docker pull -q "$DIND_IMAGE" >/dev/null;       echo "dind image:          $(show_image "$DIND_IMAGE")"
docker pull -q "$ROOTLESS_IMAGE" >/dev/null;    echo "rootless dind image: $(show_image "$ROOTLESS_IMAGE")"
docker pull -q "$REGISTRY_IMAGE" >/dev/null;    echo "registry image:      $(show_image "$REGISTRY_IMAGE")"
marker_setup
seed_work "$WORK_ROOT"

# docker_in <container> ...: run the docker client of the machine against the
# inner engine of <container> through "docker exec".
docker_in() { local c=$1; shift; docker exec "$c" docker "$@"; }

# run_way <way> <extra docker run args...> -- <image> [dockerd args...]
# Starts the runner-container, measures readiness, reads the image store,
# uses the inner Docker, measures a pull, and runs the host-marker probe.
run_way() {
  local way=$1; shift
  local runargs=() ; while [ "$1" != "--" ]; do runargs+=("$1"); shift; done; shift
  local image=$1; shift
  local c="inv24-runner-$way"
  docker rm -fv "$c" >/dev/null 2>&1 || true
  log "WAY $way: start the runner-container ($image ${runargs[*]})"
  local s; s=$(now)
  if ! docker run -d --name "$c" -e DOCKER_TLS_CERTDIR= -v "$WORK_ROOT:/work" "${runargs[@]}" "$image" "$@" >/tmp/inv24-run-$way.err 2>&1; then
    echo "RESULT T11 $way start=FAILED | $(tail -n 3 /tmp/inv24-run-$way.err | tr '\n' ' ' | cut -c1-400)"; return
  fi
  if wait_inner 90 docker exec "$c" docker; then
    echo "RESULT T11 $way inner-ready after ${WAIT_S}s (T35)"
  else
    echo "RESULT T11 $way inner-ready=NO within 90s (T35) | log: $(docker logs "$c" 2>&1 | grep -iE 'error|cannot|fail|denied|apparmor' | tail -n 3 | tr '\n' ' ' | cut -c1-400)"
    docker rm -fv "$c" >/dev/null 2>&1; return
  fi
  # preload the small image into the inner engine, so run/build/mount do not
  # wait for an inner pull; the pull itself is measured separately below.
  docker save "$SMALL_IMAGE" | docker exec -i "$c" docker load >/dev/null 2>&1 || true
  inner_facts "T11-$way" docker exec "$c" docker
  echo "RESULT T11 $way IMAGE-STORE (S17-T9 2nd half): $(docker exec "$c" docker info --format '{{.Driver}} / driver-type {{range .DriverStatus}}{{if eq (index . 0) "driver-type"}}{{index . 1}}{{end}}{{end}}' 2>&1 | cut -c1-120)"
  inner_use "T11-$way" /work docker exec "$c" docker
  # T35: time a pull of the usual image, directly from Docker Hub.
  docker exec "$c" docker pull -q "$SMALL_IMAGE" >/dev/null 2>&1 || true
  timed "T11-$way pull ${USUAL_IMAGE} (no cache)" docker exec "$c" docker pull -q "$USUAL_IMAGE"
  # the host-marker probe: can an inner privileged container reach the root fs of
  # the machine of the job? (busybox has the mknod and mount applets it needs.)
  probe "T11-$way inner-privileged-container" docker exec "$c" docker run --rm --privileged "$SMALL_IMAGE"
  docker rm -fv "$c" >/dev/null 2>&1 || true
}

# T35 with a pull-through cache in front of Docker Hub, for the privileged way.
run_way_with_mirror() {
  local way=mirror c="inv24-runner-mirror"
  mirror_start
  docker rm -fv "$c" >/dev/null 2>&1 || true
  log "WAY mirror: a privileged runner-container that uses the pull-through cache"
  docker run -d --name "$c" --network "$NET" -e DOCKER_TLS_CERTDIR= --privileged \
    "$DIND_IMAGE" dockerd --host=unix:///var/run/docker.sock --registry-mirror "http://$MIRROR_NAME:5000" >/tmp/inv24-mirror.err 2>&1 || {
      echo "RESULT T35 mirror start=FAILED | $(tail -n 3 /tmp/inv24-mirror.err | tr '\n' ' ')"; return; }
  if wait_inner 90 docker exec "$c" docker; then echo "RESULT T35 mirror inner-ready after ${WAIT_S}s"; else
    echo "RESULT T35 mirror inner-ready=NO"; docker rm -fv "$c" >/dev/null 2>&1; return; fi
  docker exec "$c" docker info --format 'registry-mirrors={{json .RegistryConfig.Mirrors}}' 2>&1 | sed 's/^/    | /'
  timed "T35 mirror pull ${USUAL_IMAGE} (empty cache)" docker exec "$c" docker pull -q "$USUAL_IMAGE"
  docker exec "$c" docker image rm -f "$USUAL_IMAGE" >/dev/null 2>&1
  timed "T35 mirror pull ${USUAL_IMAGE} (filled cache)" docker exec "$c" docker pull -q "$USUAL_IMAGE"
  echo "RESULT T35 mirror cache-received-a-request: $(docker logs "$MIRROR_NAME" 2>&1 | grep -c -iE 'manifest|blob' ) log lines about manifests or blobs"
  docker rm -fv "$c" >/dev/null 2>&1 || true
  docker rm -fv "$MIRROR_NAME" >/dev/null 2>&1 || true
  docker network rm "$NET" >/dev/null 2>&1 || true
}

# Way 1: a privileged runner-container (W2 / W5a at the runner level).
run_way privileged --privileged -- "$DIND_IMAGE"
# Way 2: a rootless runner-container (W5b / W3 at the runner level).
run_way rootless --user 1000:1000 --security-opt seccomp=unconfined --security-opt apparmor=unconfined -- "$ROOTLESS_IMAGE"
# T35 with the pull-through cache.
run_way_with_mirror

log "Sysbox as the runtime of a runner-container is in T28 (it needs the runtime installed on the machine)."
echo "T11 done"
