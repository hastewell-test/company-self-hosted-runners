#!/bin/bash
set -euo pipefail

action_folder=$(cd "$(dirname "$0")" && pwd)
sandbox_block_folder=$(cd "$action_folder/../../../blocks/sandbox" && pwd)
job_labels_file=$action_folder/compose.job-of-sandbox-labels.yaml
exit_code_when_docker_data_is_in_use=75

name_project_of_this_start() {
  local random_part
  random_part=$(od --address-radix=n --read-bytes=4 --format=x4 /dev/urandom | tr --delete ' ')
  project_name=$SANDBOX_NAME-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT-$random_part
  project_name=${project_name,,}
  project_name=${project_name//[^a-z0-9_-]/-}
  echo "project_name=$project_name" >> "$GITHUB_STATE"
}

lift_user_namespace_limit_on_github_hosted_runner() {
  if [[
    $RUNNER_ENVIRONMENT == github-hosted &&
    -e /proc/sys/kernel/apparmor_restrict_unprivileged_userns &&
    $(< /proc/sys/kernel/apparmor_restrict_unprivileged_userns) == 1
  ]]; then
    sudo sysctl --quiet --write kernel.apparmor_restrict_unprivileged_userns=0
  fi
}

remove_sandboxes_of_earlier_runs() {
  local earlier_sandboxes earlier_project earlier_runner earlier_run
  local earlier_projects=()
  earlier_sandboxes=$(
    docker ps --all --filter label=com.docker.compose.service=sandbox --filter label=runner-of-job --format \
      $'{{ .Label "com.docker.compose.project" }}\t{{ .Label "runner-of-job" }}\t{{ .Label "run-of-job" }}' |
      sort --unique
  )
  while IFS=$'\t' read -r earlier_project earlier_runner earlier_run; do
    if [[ $earlier_runner == "$RUNNER_NAME" && $earlier_run != "$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" ]]; then
      echo "::notice::The sandbox $earlier_project is removed, because an earlier run left it on the runner"
      earlier_projects+=("$earlier_project")
    fi
  done <<< "$earlier_sandboxes"
  if (( ${#earlier_projects[@]} > 0 )); then
    bash "$sandbox_block_folder/run-in-sandbox-image.sh" remove-sandbox.sh "${earlier_projects[@]}"
  fi
}

choose_docker_data_volume() {
  DOCKER_DATA_VOLUME=""
  if [[ $KEEP_IMAGES == true ]]; then
    DOCKER_DATA_VOLUME=${SANDBOX_DOCKER_DATA_VOLUME:-}
    if [[ -z $DOCKER_DATA_VOLUME ]]; then
      echo "The runner offers no place to keep images, so the sandbox's images end with it"
    fi
  fi
  export DOCKER_DATA_VOLUME
}

start_sandbox_once() {
  bash "$sandbox_block_folder/run-in-sandbox-image.sh" --name "$project_name-start" \
    --env DOCKER_DATA_VOLUME --env COMPOSE_OVERRIDE_CONTENT \
    --env RUNNER_NAME --env GITHUB_RUN_ID --env GITHUB_RUN_ATTEMPT \
    --volume "$action_folder:$action_folder:ro" \
    start-sandbox.sh "$project_name" "$job_labels_file"
}

start_sandbox() {
  local exit_code=0
  container_id=$(start_sandbox_once) || exit_code=$?
  if [[ $exit_code == "$exit_code_when_docker_data_is_in_use" ]]; then
    echo "::notice::Another sandbox keeps its images in the Docker data volume $DOCKER_DATA_VOLUME, so the images" \
      "of this sandbox end with it"
    DOCKER_DATA_VOLUME=""
    container_id=$(start_sandbox_once)
  elif (( exit_code != 0 )); then
    exit 1
  fi
}

record_container_creations_and_image_pulls_in_kept_docker_data() {
  local docker_data_folder
  if ! docker_data_folder=$(docker exec "$container_id" docker info --format '{{.DockerRootDir}}') ||
    ! docker exec --detach --user rootless "$container_id" \
      record-container-creations "$docker_data_folder/images-of-created-containers" \
      "$docker_data_folder/images-of-created-containers-for-image-removal" ||
    ! docker exec --detach --user rootless "$container_id" \
      record-image-pulls "$docker_data_folder/pulled-images"
  then
    docker logs "$container_id" || true
    exit 1
  fi
}

install_commands() {
  local command
  commands_folder=$(mktemp --directory "$RUNNER_TEMP/sandbox-commands.XXXXXX")
  for command in sandbox-docker copy-working-directory-into-sandbox; do
    install --mode 755 "$action_folder/commands/$command.sh" "$commands_folder/$command"
  done
  echo "$container_id" > "$commands_folder/sandbox-container-id"
}

write_command_outputs() {
  echo "sandbox-docker-path=$commands_folder/sandbox-docker" >> "$GITHUB_OUTPUT"
  echo "copy-working-directory-into-sandbox-path=$commands_folder/copy-working-directory-into-sandbox" \
    >> "$GITHUB_OUTPUT"
}

name_project_of_this_start
lift_user_namespace_limit_on_github_hosted_runner
remove_sandboxes_of_earlier_runs
choose_docker_data_volume
start_sandbox
if [[ -n $DOCKER_DATA_VOLUME ]]; then
  record_container_creations_and_image_pulls_in_kept_docker_data
fi
install_commands
write_command_outputs
