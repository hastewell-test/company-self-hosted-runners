#!/bin/bash
set -euo pipefail

action_folder=$(cd "$(dirname "$0")" && pwd)
sandbox_block_folder=$(cd "$action_folder/../../../blocks/sandbox" && pwd)
project_name=${STATE_project_name:-}
result_when_containers_stay_in_docker_data=containers-stay-in-docker-data

remove_start_helper_if_it_is_still_there() {
  docker rm --force "$project_name-start" > /dev/null 2>&1 || true
}

stop_sandbox() {
  local result exit_code=0
  result=$(bash "$sandbox_block_folder/run-in-sandbox-image.sh" stop-sandbox.sh "$project_name") || exit_code=$?
  if [[ $result == "$result_when_containers_stay_in_docker_data" ]]; then
    echo "::warning::The sandbox's Docker did not remove its containers, so they stay in its Docker data volume"
  fi
  return "$exit_code"
}

if [[ -z $project_name ]]; then
  exit 0
fi
remove_start_helper_if_it_is_still_there
stop_sandbox
