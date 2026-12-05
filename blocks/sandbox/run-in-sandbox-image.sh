#!/bin/bash
set -euo pipefail

sandbox_block_folder=$(cd "$(dirname "$0")" && pwd)
blocks_folder=$(dirname "$sandbox_block_folder")
script=${1:?}
shift

read_sandbox_image() {
  sandbox_image=$(awk '$1 == "image:" { print $2; exit }' "$blocks_folder/docker-image/compose.yaml")
  if [[ -z $sandbox_image ]]; then
    echo "run-in-sandbox-image: the Compose file of the Docker image names no image." >&2
    exit 1
  fi
}

read_sandbox_image
docker run --rm --user root --entrypoint sh \
  --env DOCKER_DATA_VOLUME --env COMPOSE_OVERRIDE_CONTENT \
  --env RUNNER_NAME --env GITHUB_RUN_ID --env GITHUB_RUN_ATTEMPT \
  --volume /var/run/docker.sock:/var/run/docker.sock \
  --volume "$blocks_folder:$blocks_folder:ro" \
  "$sandbox_image" "$sandbox_block_folder/$script" "$@"
