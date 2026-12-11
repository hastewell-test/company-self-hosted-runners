#!/bin/bash
set -euo pipefail

sandbox_block_folder=$(cd "$(dirname "$0")" && pwd)
blocks_folder=$(dirname "$sandbox_block_folder")
docker_run_options=()
exit_code_when_no_image_is_named=78

log() {
  echo "run-in-sandbox-image: $*" >&2
}

read_options() {
  while [[ ${1:-} == --* ]]; do
    case $1 in
      --env | --label | --name | --volume)
        docker_run_options+=("$1" "${2:?}")
        shift 2
        ;;
      *)
        log "the option is none of --env, --label, --name and --volume: $1"
        exit 1
        ;;
    esac
  done
  script=${1:?}
  script_arguments=("${@:2}")
}

read_sandbox_image() {
  sandbox_image=$(awk '$1 == "image:" { print $2; exit }' "$blocks_folder/docker-image/compose.yaml")
  if [[ -z $sandbox_image ]]; then
    log "the Compose file of the Docker image names no image."
    exit "$exit_code_when_no_image_is_named"
  fi
}

read_options "$@"
read_sandbox_image
docker run --rm --init --env TINI_KILL_PROCESS_GROUP=1 --user root --entrypoint sh \
  "${docker_run_options[@]}" \
  --volume /var/run/docker.sock:/var/run/docker.sock \
  --volume "$blocks_folder:$blocks_folder:ro" \
  "$sandbox_image" "$sandbox_block_folder/$script" "${script_arguments[@]}"
