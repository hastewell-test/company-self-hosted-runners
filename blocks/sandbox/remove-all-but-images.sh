#!/bin/sh
set -eu

docker ps --all --quiet | xargs --no-run-if-empty docker rm --force --volumes > /dev/null
docker volume prune --all --force > /dev/null
docker network prune --force > /dev/null
