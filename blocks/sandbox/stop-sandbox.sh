#!/bin/sh
set -eu

project_name=${1:?}
sandbox_block_folder=$(dirname "$0")

log() {
  echo "stop-sandbox: $1" >&2
}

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
    log "the sandbox's Docker did not remove its containers, so they stay in its Docker data volume."
  fi
  docker stop --time 30 "$container_id" > /dev/null || true
}

container_id=$(container_of_sandbox)
if [ -n "$container_id" ] && docker_data_outlives_sandbox; then
  leave_only_images_in_docker_data
fi
sh "$sandbox_block_folder/remove-sandbox.sh" "$project_name"
