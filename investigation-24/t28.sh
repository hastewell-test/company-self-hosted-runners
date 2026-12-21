#!/usr/bin/env bash
# investigation test 24, part T28 (way W4a, the runtime Sysbox).
# Sysbox is installed in the job. Then a container runs with this runtime, with
# its own Docker inside, and WITHOUT a privileged container. The test shows
# whether W4a works on a runner of GitHub, and whether the host of the job stays
# out of reach from inside (the sandbox holds). T35 is measured here for this way.
#
# The container used, nestybox/alpine-docker, is a small image that already holds
# Docker and starts it. It stands for "a dev container with Docker inside". The
# dev container feature docker-in-docker cannot be used with Sysbox, because the
# feature sets --privileged and Sysbox refuses that flag (research OD, part 3.4).
set -uo pipefail
source "$(dirname "$0")/lib.sh"
SYSBOX_VERSION=0.7.2
# The container that runs with the Sysbox runtime. docker:dind holds Docker and
# its entrypoint starts the daemon and keeps the container running. Under Sysbox
# it runs WITHOUT --privileged. It stands for "a dev container with Docker inside".
SYS_IMAGE=${SYS_IMAGE:-docker:dind}
declare -A SYS_SHA=(
  [amd64]=50cde0e1124c2f028792ca66ab6b3949730ec38768dca1ef93d669802275ddd9
  [arm64]=b565c1ae4fbd4df4892e771edf121e4308db5b4699402b45768d00cda52ea2e9
)
show_versions
marker_setup

case "${RUNNER_ARCH:-$(uname -m)}" in
  X64|x86_64|amd64) ARCH=amd64 ;;
  ARM64|aarch64|arm64) ARCH=arm64 ;;
  *) ARCH=amd64 ;;
esac
echo "architecture for the package: $ARCH"

log "download the Sysbox package and verify its checksum"
DEB_DIR=$(mktemp -d); DEB="$DEB_DIR/sysbox-ce_${SYSBOX_VERSION}.linux_${ARCH}.deb"
URL="https://github.com/nestybox/sysbox/releases/download/v${SYSBOX_VERSION}/sysbox-ce_${SYSBOX_VERSION}.linux_${ARCH}.deb"
if ! curl -fsSL -o "$DEB" "$URL"; then echo "RESULT T28 download=FAILED from $URL"; exit 0; fi
GOT=$(sha256sum "$DEB" | awk '{print $1}')
echo "RESULT T28 checksum expected=${SYS_SHA[$ARCH]} got=$GOT match=$([ "$GOT" = "${SYS_SHA[$ARCH]}" ] && echo yes || echo NO)"
[ "$GOT" = "${SYS_SHA[$ARCH]}" ] || { echo "the checksum does not match; the package is not installed"; exit 0; }

log "install Sysbox (it configures and restarts the Docker of the runner)"
sudo apt-get install -y jq >/dev/null 2>&1 || true
# The installer restarts Docker; the stop of the own containers it recommends is
# not needed, because the runner is fresh for this job.
timed "T28 install sysbox" sudo DEBIAN_FRONTEND=noninteractive apt-get install -y "$DEB"
echo "RESULT T28 install rc=${TIMED_RC}"
if [ "${TIMED_RC:-1}" -ne 0 ]; then
  echo "install failed; the distro of this runner may be outside the supported list of Sysbox $SYSBOX_VERSION"
  echo "installer output (tail):"; sudo apt-get install -y "$DEB" 2>&1 | tail -n 8 | sed 's/^/    | /'
  exit 0
fi
echo "systemctl status of sysbox:"; systemctl status sysbox --no-pager -n 6 2>&1 | sed 's/^/    | /' || true
echo "RESULT T28 docker-knows-the-runtime: $(docker info --format '{{json .Runtimes}}' 2>&1 | cut -c1-300)"

log "start a container with the runtime sysbox-runc, with its own Docker inside (no privileged)"
docker pull -q "$SYS_IMAGE" >/dev/null 2>&1 || { echo "RESULT T28 pull-image=FAILED (no $ARCH variant of $SYS_IMAGE?)"; }
C=inv24-sysbox
docker rm -fv "$C" >/dev/null 2>&1 || true
seed_work "$WORK_ROOT"
s=$(now)
if ! docker run -d --name "$C" --runtime=sysbox-runc -e DOCKER_TLS_CERTDIR= -v "$WORK_ROOT:/work" "$SYS_IMAGE" >/tmp/t28-run.err 2>&1; then
  echo "RESULT T28 start-with-sysbox=FAILED | $(tail -n 4 /tmp/t28-run.err | tr '\n' ' ' | cut -c1-400)"; exit 0
fi
echo "RESULT T28 started with sysbox-runc, container inspect runtime: $(docker inspect -f '{{.HostConfig.Runtime}}' "$C")"
if wait_inner 90 docker exec "$C" docker; then echo "RESULT T28 inner-docker-ready after $(elapsed "$s")s (T35)"; else
  echo "RESULT T28 inner-docker-ready=NO within 90s (T35)"
  echo "  container state: $(docker inspect -f 'status={{.State.Status}} exitcode={{.State.ExitCode}} error={{.State.Error}}' "$C" 2>&1 | cut -c1-200)"
  echo "  container log (tail): $(docker logs "$C" 2>&1 | tail -n 6 | tr '\n' ' ' | cut -c1-600)"
  docker rm -fv "$C" >/dev/null 2>&1; exit 0
fi

docker save "$SMALL_IMAGE" | docker exec -i "$C" docker load >/dev/null 2>&1 || true
inner_facts "T28" docker exec "$C" docker
inner_use "T28" /work docker exec "$C" docker
timed "T28 pull ${USUAL_IMAGE}" docker exec "$C" docker pull -q "$USUAL_IMAGE"

log "does the sandbox hold? the marker file of the machine of the job must stay out of reach"
# From the sysbox container itself (root inside):
probe "T28 sysbox-container-root" docker exec "$C"
# From an inner privileged container that the sysbox container's own Docker starts:
probe "T28 inner-privileged-container" docker exec "$C" docker run --rm --privileged "$SMALL_IMAGE"

log "cleanup of the container (the runner itself is thrown away after the job)"
docker rm -fv "$C" >/dev/null 2>&1 || true
rm -rf "$DEB_DIR"
echo "T28 done"
