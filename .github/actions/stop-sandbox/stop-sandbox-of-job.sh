#!/bin/bash
set -euo pipefail

sandbox_block_folder=$(cd "$GITHUB_ACTION_PATH/../../../blocks/sandbox" && pwd)

if ! project_name=$(docker inspect --format '{{ index .Config.Labels "com.docker.compose.project" }}' "$CONTAINER_ID")
then
  echo "The sandbox's container is already gone."
  exit 0
fi

if [[ -z $project_name ]]; then
  docker rm --force --volumes "$CONTAINER_ID"
  exit 0
fi

bash "$sandbox_block_folder/run-in-sandbox-image.sh" stop-sandbox.sh "$project_name"
