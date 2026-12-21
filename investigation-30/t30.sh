#!/usr/bin/env bash
# investigation test 30, part T30: the probe for a rootless Docker daemon in a
# second container (way W5b).
# The setup is the one of investigation test 24 (investigation-24/t30.sh, the
# function w5b): docker:dind-rootless as a second container, used from a normal
# container that holds only the client. The variants are the ones of that test:
# with --privileged, with the smaller grants, and with --privileged after the
# kernel setting for unprivileged user namespaces was relaxed. Only the probe
# runs here, from the inner container that the rootless daemon starts.
# Before that, the control for the image from which the probe runs.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
image_facts "$SMALL_IMAGE"
docker pull -q "$ROOTLESS_IMAGE" >/dev/null 2>&1 || echo "could not pull $ROOTLESS_IMAGE"
docker pull -q "$CLI_IMAGE" >/dev/null 2>&1 || echo "could not pull $CLI_IMAGE"
echo "IMAGE $(show_image "$ROOTLESS_IMAGE")"
echo "IMAGE $(show_image "$CLI_IMAGE")"
marker_setup

log "CONTROL: the probe from a plain privileged container of the image"
control "$SMALL_IMAGE"

GRANTS_SMALL=( --security-opt seccomp=unconfined --security-opt apparmor=unconfined --security-opt systempaths=unconfined --device /dev/net/tun )

# w5b <tag> <extra docker run args for the second container...>
w5b() {
  local tag=$1; shift
  local d="inv30-rootless-$tag"
  docker rm -fv "$d" >/dev/null 2>&1 || true
  docker network inspect "$NET" >/dev/null 2>&1 || docker network create "$NET" >/dev/null
  log "W5b [$tag]: start docker:dind-rootless as a second container ($*)"
  if ! docker run -d --name "$d" --network "$NET" -e DOCKER_TLS_CERTDIR= \
        -v "$WORK_ROOT:/work" "$@" "$ROOTLESS_IMAGE" \
        dockerd-entrypoint.sh --host=tcp://0.0.0.0:2375 >/tmp/inv30-t30-$tag.err 2>&1; then
    echo "RESULT T30 W5b-$tag start=FAILED | $(tail -n 4 /tmp/inv30-t30-$tag.err | tr '\n' ' ' | cut -c1-400)"; return
  fi
  local ready=no i
  for i in $(seq 1 120); do
    if docker run --rm --network "$NET" -e DOCKER_HOST=tcp://$d:2375 "$CLI_IMAGE" docker info >/dev/null 2>&1; then ready=yes; break; fi
    docker ps --filter "name=$d" --filter status=running -q | grep -q . || break
    sleep 0.5
  done
  if [ "$ready" != yes ]; then
    echo "RESULT T30 W5b-$tag inner-ready=NO | daemon log: $(docker logs "$d" 2>&1 | grep -iE 'error|denied|permission|userns|namespace|apparmor|seccomp|operation not permitted' | tail -n 4 | tr '\n' ' ' | cut -c1-500)"
    docker rm -fv "$d" >/dev/null 2>&1; return
  fi
  echo "RESULT T30 W5b-$tag inner-ready=yes"
  local dh="-e DOCKER_HOST=tcp://$d:2375"
  docker save "$SMALL_IMAGE" | docker run -i --rm --network "$NET" $dh "$CLI_IMAGE" docker load >/dev/null 2>&1 || true
  inner_engine "T30 W5b-$tag" docker run --rm --network "$NET" $dh "$CLI_IMAGE" docker
  probe_both "T30 W5b-$tag inner container" docker run --rm --network "$NET" $dh "$CLI_IMAGE" docker run --rm --privileged "$SMALL_IMAGE"
  docker rm -fv "$d" >/dev/null 2>&1 || true
}

w5b privileged --privileged
w5b smaller-grants "${GRANTS_SMALL[@]}"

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
sudo rm -f "$MARKER"
echo "T30 done"
