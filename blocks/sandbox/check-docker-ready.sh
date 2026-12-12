#!/bin/sh
set -eu

: "${DOCKER_READY_MARKER:?}"

[ -f "$DOCKER_READY_MARKER" ]
docker info > /dev/null
