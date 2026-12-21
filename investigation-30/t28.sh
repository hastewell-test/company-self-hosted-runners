#!/usr/bin/env bash
# investigation test 30, part T28: the probe for the runtime Sysbox.
# The setup is the one of investigation test 24 (investigation-24/t28.sh):
# Sysbox is installed in the job, then a docker:dind container runs with the
# runtime sysbox-runc and WITHOUT --privileged. Only the probe runs here, in
# two places:
#   - root of the Sysbox container,
#   - an inner privileged container that its Docker starts.
# Before that, the control for the two images from which a probe runs, once
# before the install of Sysbox and once after it.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
SYSBOX_VERSION=0.7.2
SYS_IMAGE=${SYS_IMAGE:-docker:dind}
declare -A SYS_SHA=(
  [amd64]=50cde0e1124c2f028792ca66ab6b3949730ec38768dca1ef93d669802275ddd9
  [arm64]=b565c1ae4fbd4df4892e771edf121e4308db5b4699402b45768d00cda52ea2e9
)
show_versions
image_facts "$SMALL_IMAGE"
image_facts "$SYS_IMAGE"
marker_setup

case "${RUNNER_ARCH:-$(uname -m)}" in
  X64|x86_64|amd64) ARCH=amd64 ;;
  ARM64|aarch64|arm64) ARCH=arm64 ;;
  *) ARCH=amd64 ;;
esac
echo "architecture for the package: $ARCH"

log "CONTROL before the install of Sysbox: the probe from a plain privileged container of each image"
control "$SMALL_IMAGE" "before-install"
control "$SYS_IMAGE" "before-install"

log "download the Sysbox package and verify its checksum"
DEB_DIR=$(mktemp -d); DEB="$DEB_DIR/sysbox-ce_${SYSBOX_VERSION}.linux_${ARCH}.deb"
URL="https://github.com/nestybox/sysbox/releases/download/v${SYSBOX_VERSION}/sysbox-ce_${SYSBOX_VERSION}.linux_${ARCH}.deb"
if ! curl -fsSL -o "$DEB" "$URL"; then echo "RESULT T28 download=FAILED from $URL"; echo "T28 done"; exit 0; fi
GOT=$(sha256sum "$DEB" | awk '{print $1}')
echo "RESULT T28 checksum expected=${SYS_SHA[$ARCH]} got=$GOT match=$([ "$GOT" = "${SYS_SHA[$ARCH]}" ] && echo yes || echo NO)"
[ "$GOT" = "${SYS_SHA[$ARCH]}" ] || { echo "the checksum does not match; the package is not installed"; echo "T28 done"; exit 0; }

log "install Sysbox (it configures and restarts the Docker of the runner)"
sudo apt-get install -y jq >/dev/null 2>&1 || true
install_sysbox() { sudo DEBIAN_FRONTEND=noninteractive apt-get install -y "$DEB" >/tmp/inv30-sysbox-install.log 2>&1; }
timed "T28 install sysbox" install_sysbox
echo "RESULT T28 install rc=${TIMED_RC}"
if [ "${TIMED_RC:-1}" -ne 0 ]; then
  echo "installer output (tail):"; tail -n 8 /tmp/inv30-sysbox-install.log | sed 's/^/    | /'
  echo "T28 done"; exit 0
fi
echo "RESULT T28 docker-knows-the-runtime: $(docker info --format '{{json .Runtimes}}' 2>&1 | cut -c1-300)"
echo "RESULT T28 sysbox version: $(sysbox-runc --version 2>&1 | tr '\n' ' ' | cut -c1-300)"

log "CONTROL after the install of Sysbox: the probe from a plain privileged container of each image (default runtime)"
control "$SMALL_IMAGE" "after-install"
control "$SYS_IMAGE" "after-install"

log "start a container with the runtime sysbox-runc, with its own Docker inside (no privileged)"
C=inv30-sysbox
docker rm -fv "$C" >/dev/null 2>&1 || true
if ! docker run -d --name "$C" --runtime=sysbox-runc -e DOCKER_TLS_CERTDIR= -v "$WORK_ROOT:/work" "$SYS_IMAGE" >/tmp/inv30-t28-run.err 2>&1; then
  echo "RESULT T28 start-with-sysbox=FAILED | $(tail -n 4 /tmp/inv30-t28-run.err | tr '\n' ' ' | cut -c1-400)"; echo "T28 done"; exit 0
fi
echo "RESULT T28 started with sysbox-runc, container inspect: runtime=$(docker inspect -f '{{.HostConfig.Runtime}} privileged={{.HostConfig.Privileged}}' "$C")"
if wait_inner 90 docker exec "$C" docker; then echo "RESULT T28 inner-docker-ready after ${WAIT_S}s"; else
  echo "RESULT T28 inner-docker-ready=NO within 90s"
  echo "  container state: $(docker inspect -f 'status={{.State.Status}} exitcode={{.State.ExitCode}} error={{.State.Error}}' "$C" 2>&1 | cut -c1-200)"
  echo "  container log (tail): $(docker logs "$C" 2>&1 | tail -n 6 | tr '\n' ' ' | cut -c1-600)"
  docker rm -fv "$C" >/dev/null 2>&1; echo "T28 done"; exit 0
fi
docker save "$SMALL_IMAGE" | docker exec -i "$C" docker load >/dev/null 2>&1 || true
inner_engine "T28" docker exec "$C" docker

log "the probe: root of the Sysbox container"
probe_both "T28 root of the Sysbox container" docker exec "$C"

log "the probe: an inner privileged container that the Docker of the Sysbox container starts"
probe_both "T28 inner privileged container" docker exec "$C" docker run --rm --privileged "$SMALL_IMAGE"

docker rm -fv "$C" >/dev/null 2>&1 || true
rm -rf "$DEB_DIR"
sudo rm -f "$MARKER"
echo "T28 done"
