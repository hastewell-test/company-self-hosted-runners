#!/bin/sh
set -eu

project_name=${1:?}
shift
docker_data_volume=${DOCKER_DATA_VOLUME:-}
compose_override_content=${COMPOSE_OVERRIDE_CONTENT:-}
sandbox_block_folder=$(dirname "$0")
exit_code_when_docker_data_is_in_use=75

use_compose_files() {
  local file
  COMPOSE_FILE=$sandbox_block_folder/compose.yaml
  if [ -n "$docker_data_volume" ]; then
    COMPOSE_FILE=$sandbox_block_folder/compose.docker-data-volume.yaml
    COMPOSE_FILE=$COMPOSE_FILE:$sandbox_block_folder/compose.docker-data-outlives-sandbox.yaml
  fi
  for file in "$@"; do
    COMPOSE_FILE=$COMPOSE_FILE:$file
  done
  if [ -n "$compose_override_content" ]; then
    override_file=$(mktemp)
    trap 'rm -f "$override_file"' EXIT
    printf '%s\n' "$compose_override_content" > "$override_file"
    COMPOSE_FILE=$COMPOSE_FILE:$override_file
  fi
  export COMPOSE_PROJECT_NAME="$project_name" COMPOSE_FILE
}

sandbox_exit_code() {
  docker inspect --format '{{.State.ExitCode}}' "$(docker compose ps --all --quiet sandbox)" 2> /dev/null
}

docker_data_is_in_use() {
  [ -n "$docker_data_volume" ] && [ "$(sandbox_exit_code)" = "$exit_code_when_docker_data_is_in_use" ]
}

stop_project() {
  docker compose down --volumes > /dev/null 2>&1 || true
}

give_up() {
  docker compose logs >&2 || true
  stop_project
  exit 1
}

leave_only_images_in_docker_data() {
  docker exec "$container_id" remove-all-but-images > /dev/null || give_up
}

use_compose_files "$@"
if [ -n "$docker_data_volume" ]; then
  docker volume create "$docker_data_volume" > /dev/null
fi
if ! docker compose up --detach --wait >&2; then
  if docker_data_is_in_use; then
    stop_project
    exit "$exit_code_when_docker_data_is_in_use"
  fi
  give_up
fi
container_id=$(docker compose ps --quiet sandbox) || give_up
if [ -n "$docker_data_volume" ]; then
  leave_only_images_in_docker_data
fi
echo "$container_id"
