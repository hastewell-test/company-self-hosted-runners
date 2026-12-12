#!/bin/bash
set -euo pipefail

action_folder=$(cd "$(dirname "$0")" && pwd)
sandbox_block_folder=$(cd "$action_folder/../../../blocks/sandbox" && pwd)
job_labels_file=$action_folder/compose.job-of-sandbox-labels.yaml
labels_removed_at_runner_start_file=$action_folder/compose.labels-removed-at-runner-start.yaml
job_of_sandbox_file=$RUNNER_TEMP/job-of-sandbox
exit_code_when_docker_data_is_in_use=75
exit_code_when_no_image_is_named=78

random_id() {
  od --address-radix=n --read-bytes=8 --format=x8 /dev/urandom | tr --delete ' '
}

read_keep_images_input() {
  local value=${KEEP_IMAGES-}
  local trimmed=${value#"${value%%[![:space:]]*}"}
  trimmed=${trimmed%"${trimmed##*[![:space:]]}"}
  case $trimmed in
    true | True | TRUE) keep_images=true ;;
    false | False | FALSE) keep_images=false ;;
    *)
      value=${value//'%'/%25}
      value=${value//$'\r'/%0D}
      value=${value//$'\n'/%0A}
      echo "::error::The input keep-images is neither true nor false (true, True, TRUE, false, False or FALSE): $value"
      exit 1
      ;;
  esac
}

name_job_of_sandbox_once_per_job() {
  if [[ ! -s $job_of_sandbox_file ]]; then
    random_id > "$job_of_sandbox_file"
  fi
  JOB_OF_SANDBOX=$(< "$job_of_sandbox_file")
  export JOB_OF_SANDBOX
}

name_project_of_this_start() {
  project_name=sandbox-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT-$(random_id)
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

run_in_sandbox_image() {
  local exit_code=0
  helper_output=$(bash "$sandbox_block_folder/run-in-sandbox-image.sh" "$@") || exit_code=$?
  if (( exit_code == exit_code_when_no_image_is_named )); then
    echo "::error::The Compose file of the Docker image names no image"
    exit 1
  fi
  return "$exit_code"
}

remove_sandboxes_that_earlier_jobs_left_on_the_runner() {
  local project
  run_in_sandbox_image remove-leftovers.sh "runner-of-job=$RUNNER_NAME" "job-of-sandbox=$JOB_OF_SANDBOX"
  for project in $helper_output; do
    echo "::notice::The sandbox $project is removed, because an earlier job left it on the runner"
  done
}

choose_docker_data_volume() {
  DOCKER_DATA_VOLUME=""
  if [[ $keep_images == true ]]; then
    DOCKER_DATA_VOLUME=${SANDBOX_DOCKER_DATA_VOLUME:-}
    if [[ -z $DOCKER_DATA_VOLUME ]]; then
      echo "The runner offers no place to keep images, so the sandbox's images end with it"
    fi
  fi
  export DOCKER_DATA_VOLUME
}

keep_records_in_kept_docker_data() {
  if [[
    -z ${SANDBOX_DOCKER_DATA_RECORDS_KEEPING_DAYS:-} || -z ${SANDBOX_DOCKER_DATA_CONTAINER_CREATIONS_RECORD:-} ||
    -z ${SANDBOX_DOCKER_DATA_PULLED_IMAGES_RECORD:-} || -z ${SANDBOX_DOCKER_DATA_MADE_IMAGES_RECORD:-}
  ]]; then
    echo "::notice::The runner gives no keeping time or no record names for records in the Docker data volume" \
      "$DOCKER_DATA_VOLUME, so the sandbox records no images"
    return
  fi
  export DOCKER_DATA_VOLUME_RECORDS_KEEPING_DAYS=$SANDBOX_DOCKER_DATA_RECORDS_KEEPING_DAYS
  export DOCKER_DATA_VOLUME_CONTAINER_CREATIONS_RECORD=$SANDBOX_DOCKER_DATA_CONTAINER_CREATIONS_RECORD
  export DOCKER_DATA_VOLUME_PULLED_IMAGES_RECORD=$SANDBOX_DOCKER_DATA_PULLED_IMAGES_RECORD
  export DOCKER_DATA_VOLUME_MADE_IMAGES_RECORD=$SANDBOX_DOCKER_DATA_MADE_IMAGES_RECORD
}

choose_helper_options_and_compose_files() {
  helper_options=(
    --name "$project_name-start" --label "runner-of-job=$RUNNER_NAME" --label "job-of-sandbox=$JOB_OF_SANDBOX"
  )
  compose_files=("$job_labels_file")
  if [[ -n ${LABEL_REMOVED_AT_RUNNER_START:-} ]]; then
    helper_options+=(--label "$LABEL_REMOVED_AT_RUNNER_START" --env LABEL_REMOVED_AT_RUNNER_START)
    compose_files+=("$labels_removed_at_runner_start_file")
  fi
}

start_sandbox_once() {
  run_in_sandbox_image "${helper_options[@]}" \
    --env DOCKER_DATA_VOLUME --env RUNNER_NAME --env JOB_OF_SANDBOX \
    --env DOCKER_DATA_VOLUME_RECORDS_KEEPING_DAYS --env DOCKER_DATA_VOLUME_CONTAINER_CREATIONS_RECORD \
    --env DOCKER_DATA_VOLUME_PULLED_IMAGES_RECORD --env DOCKER_DATA_VOLUME_MADE_IMAGES_RECORD \
    --volume "$action_folder:$action_folder:ro" \
    start-sandbox.sh "$project_name" "${compose_files[@]}"
}

start_sandbox() {
  local exit_code=0
  start_sandbox_once || exit_code=$?
  if [[ $exit_code == "$exit_code_when_docker_data_is_in_use" ]]; then
    echo "::notice::Another sandbox keeps its images in the Docker data volume $DOCKER_DATA_VOLUME, so the images" \
      "of this sandbox end with it"
    DOCKER_DATA_VOLUME=""
    start_sandbox_once
  elif (( exit_code != 0 )); then
    exit 1
  fi
  container_id=$helper_output
}

install_commands() {
  local command
  commands_folder=$(mktemp --directory "$RUNNER_TEMP/sandbox-commands.XXXXXX")
  for command in sandbox-docker bring-working-directory-into-sandbox-volume git-config-without-credentials; do
    install --mode 755 "$action_folder/commands/$command.sh" "$commands_folder/$command"
  done
  echo "$container_id" > "$commands_folder/sandbox-container-id"
}

write_command_outputs() {
  echo "sandbox-docker-path=$commands_folder/sandbox-docker" >> "$GITHUB_OUTPUT"
  echo "bring-working-directory-into-sandbox-volume-path=$commands_folder/bring-working-directory-into-sandbox-volume" \
    >> "$GITHUB_OUTPUT"
  echo "git-config-without-credentials-path=$commands_folder/git-config-without-credentials" >> "$GITHUB_OUTPUT"
}

read_keep_images_input
name_job_of_sandbox_once_per_job
name_project_of_this_start
lift_user_namespace_limit_on_github_hosted_runner
remove_sandboxes_that_earlier_jobs_left_on_the_runner
choose_docker_data_volume
if [[ -n $DOCKER_DATA_VOLUME ]]; then
  keep_records_in_kept_docker_data
fi
choose_helper_options_and_compose_files
start_sandbox
install_commands
write_command_outputs
