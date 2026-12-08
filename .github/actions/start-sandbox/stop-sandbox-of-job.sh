#!/bin/bash
set -euo pipefail

action_folder=$(cd "$(dirname "$0")" && pwd)
sandbox_block_folder=$(cd "$action_folder/../../../blocks/sandbox" && pwd)
project_name=${STATE_project_name:-}

remove_start_helper_if_it_is_still_there() {
  docker rm --force "$project_name-start" > /dev/null 2>&1 || true
}

if [[ -z $project_name ]]; then
  exit 0
fi
remove_start_helper_if_it_is_still_there
bash "$sandbox_block_folder/run-in-sandbox-image.sh" stop-sandbox.sh "$project_name"
