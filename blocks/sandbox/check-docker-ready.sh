#!/bin/sh
set -eu

docker_ready_marker=/run/sandbox-docker-ready

[ -f "$docker_ready_marker" ]
docker info > /dev/null
