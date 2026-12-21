#!/usr/bin/env bash
# investigation test 21, part T9 (first half):
# which image store the Docker of a runner of GitHub uses,
# and whether this Docker can mount an image into a container.
set -uo pipefail
echo "T9 started at $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "label of the runner: ${RUNNER_LABEL:-} | ImageOS=${ImageOS:-} ImageVersion=${ImageVersion:-} | RUNNER_ARCH=${RUNNER_ARCH:-} | $(uname -srm)"
echo "--- docker version"
docker version --format 'client {{.Client.Version}} | engine {{.Server.Version}}'
docker version | grep -A1 -E '^ (containerd|runc):' | grep -E 'containerd|runc|Version' | tr '\n' ' '; echo
echo "--- the one command of the test"
echo "RESULT T9 runner=${RUNNER_LABEL:-} image=${ImageOS:-}-${ImageVersion:-} | $(docker info --format 'engine={{.ServerVersion}} storage-driver={{.Driver}} driver-status={{json .DriverStatus}}')"
docker info 2>/dev/null | grep -E 'Storage Driver|driver-type|Backing Filesystem|Docker Root Dir' || true
echo "--- settings file of the engine"
if [ -f /etc/docker/daemon.json ]; then cat /etc/docker/daemon.json; else echo "no /etc/docker/daemon.json"; fi
echo "--- images that the Docker of the runner already holds"
docker images --format '{{.Repository}}:{{.Tag}} {{.Size}}' | sort | head -n 40
echo "(end of the list)"
echo "--- an image mount, tried once with a small image"
docker pull -q busybox:latest
if out=$(docker run --rm --mount type=image,source=busybox:latest,target=/mounted-image busybox:latest sh -c 'ls /mounted-image | tr "\n" " "; touch /mounted-image/x 2>&1 || true' 2>&1); then
  echo "RESULT T9 runner=${RUNNER_LABEL:-} image-mount=works | inside: $out"
else
  echo "RESULT T9 runner=${RUNNER_LABEL:-} image-mount=fails | message: $(echo "$out" | tail -n 3 | tr '\n' ' ' | cut -c1-500)"
fi
echo "T9 done"
