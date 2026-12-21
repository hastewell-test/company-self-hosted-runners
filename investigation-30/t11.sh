#!/usr/bin/env bash
# investigation test 30, part T11: the probe for the privileged way.
# The setup is the one of investigation test 24 (investigation-24/t11.sh, the
# way "privileged"): a privileged docker:dind container on the machine of the
# job, with its own Docker inside. Only the probe runs here, in two places:
#   - top level: root of the privileged container itself,
#   - two levels deep: an inner privileged container that its Docker starts.
# Before that, the control for the two images from which a probe runs.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
image_facts "$SMALL_IMAGE"
image_facts "$DIND_IMAGE"
marker_setup

log "CONTROL: the probe from a plain privileged container of each image"
control "$SMALL_IMAGE"
control "$DIND_IMAGE"

c=inv30-runner-privileged
docker rm -fv "$c" >/dev/null 2>&1 || true
log "start the privileged container with its own Docker ($DIND_IMAGE --privileged)"
if ! docker run -d --name "$c" -e DOCKER_TLS_CERTDIR= -v "$WORK_ROOT:/work" --privileged "$DIND_IMAGE" >/tmp/inv30-run.err 2>&1; then
  echo "RESULT T11 privileged start=FAILED | $(tail -n 3 /tmp/inv30-run.err | tr '\n' ' ' | cut -c1-400)"; echo "T11 done"; exit 0
fi
if wait_inner 90 docker exec "$c" docker; then
  echo "RESULT T11 privileged inner-ready after ${WAIT_S}s"
else
  echo "RESULT T11 privileged inner-ready=NO within 90s | log: $(docker logs "$c" 2>&1 | grep -iE 'error|cannot|fail|denied|apparmor' | tail -n 3 | tr '\n' ' ' | cut -c1-400)"
  docker rm -fv "$c" >/dev/null 2>&1; echo "T11 done"; exit 0
fi
docker save "$SMALL_IMAGE" | docker exec -i "$c" docker load >/dev/null 2>&1 || true
inner_engine "T11 privileged" docker exec "$c" docker

log "the probe, top level: root of the privileged container itself"
probe_both "T11 top-level root of the privileged container" docker exec "$c"

log "the probe, two levels deep: an inner privileged container"
probe_both "T11 inner privileged container" docker exec "$c" docker run --rm --privileged "$SMALL_IMAGE"

docker rm -fv "$c" >/dev/null 2>&1 || true
sudo rm -f "$MARKER"
echo "T11 done"
