#!/bin/sh
set -eu

project_name=${1:?}
sandbox_block_folder=$(dirname "$0")
result_when_containers_stay_in_docker_data=containers-stay-in-docker-data

container_of_sandbox() {
  docker ps --all --quiet --filter "label=com.docker.compose.project=$project_name" \
    --filter label=com.docker.compose.service=sandbox
}

docker_data_outlives_sandbox() {
  [ "$(
    docker inspect --format \
      '{{ range .Config.Env }}{{ if eq . "DOCKER_DATA_OUTLIVES_SANDBOX=yes" }}yes{{ end }}{{ end }}' \
      "$container_id" 2> /dev/null
  )" = yes ]
}

leave_only_images_in_docker_data() {
  if ! docker exec "$container_id" remove-all-but-images > /dev/null; then
    echo "$result_when_containers_stay_in_docker_data"
  fi
  docker stop "$container_id" > /dev/null || true
}

container_id=$(container_of_sandbox)
if [ -n "$container_id" ] && docker_data_outlives_sandbox; then
  leave_only_images_in_docker_data
fi
sh "$sandbox_block_folder/remove-sandbox.sh" "$project_name"
