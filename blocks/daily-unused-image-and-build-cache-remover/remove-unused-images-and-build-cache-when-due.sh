#!/bin/sh
set -eu

: "${JOB_DOCKER_DATA_VOLUME:?}" "${UNUSED_DAYS:?}" "${MAX_SIZE:?}" "${ROUND_DUE_IF_LAST_ROUND_BEFORE:?}"
runner_docker_creations_record_file=${RUNNER_DOCKER_CONTAINER_CREATIONS_RECORD_FILE:?}
job_docker_creations_record_name=${JOB_DOCKER_CONTAINER_CREATIONS_RECORD_IN_DATA_VOLUME:?}
job_docker_data_folder=/storage/${JOB_DOCKER_DATA_VOLUME_IN_STORAGE:?}
sandbox_block_folder=/blocks/sandbox
helper_project_name=job-docker-image-and-build-cache-removal
last_uses_name=last-uses-of-images
last_finished_round_file=/storage/last-finished-image-removal-round
helper_exit_code_when_docker_data_is_in_use=75
seconds_between_rounds=$((24 * 60 * 60))
helper_start_log=$(mktemp)

log() {
  echo "remove-unused-images-and-build-cache-when-due: $*" >&2
}

start_helper() {
  DOCKER_DATA_VOLUME=$JOB_DOCKER_DATA_VOLUME sh "$sandbox_block_folder/start-sandbox.sh" "$helper_project_name" \
    2> "$helper_start_log"
}

stop_helper() {
  sh "$sandbox_block_folder/stop-sandbox.sh" "$helper_project_name" > /dev/null 2>&1 || true
}

remove_unused_images_and_build_cache_of_runner_docker() {
  if ! remove-unused-images-and-build-cache "$runner_docker_creations_record_file" "/storage/$last_uses_name" \
    /images/saved-image-digests; then
    log "could not remove the unused images and build cache of the runner Docker"
  fi
}

remove_unused_images_and_build_cache_in_helper() {
  local container_id=$1 docker_data_volume_folder
  docker_data_volume_folder=$(docker exec "$container_id" printenv DOCKER_DATA_VOLUME_FOLDER) &&
    docker exec --user rootless --env UNUSED_DAYS --env MAX_SIZE "$container_id" \
      remove-unused-images-and-build-cache "$docker_data_volume_folder/$job_docker_creations_record_name" \
      "$docker_data_volume_folder/$last_uses_name"
}

job_docker_holds_data() {
  [ -n "$(ls -A "$job_docker_data_folder" 2> /dev/null)" ]
}

remove_unused_images_and_build_cache_of_job_docker() {
  local container_id exit_code=0
  if ! job_docker_holds_data; then
    return 0
  fi
  stop_helper
  container_id=$(start_helper) || exit_code=$?
  if [ "$exit_code" = "$helper_exit_code_when_docker_data_is_in_use" ]; then
    log "a job uses the job Docker, so its unused images and build cache are removed at the next start"
    return 1
  fi
  if [ "$exit_code" != 0 ]; then
    cat "$helper_start_log" >&2
    log "could not start the helper for the job Docker, so its unused images and build cache stay until tomorrow"
    return 0
  fi
  if ! remove_unused_images_and_build_cache_in_helper "$container_id"; then
    log "could not remove the unused images and build cache of the job Docker"
  fi
  stop_helper
}

last_finished_round() {
  local time
  time=$(cat "$last_finished_round_file" 2> /dev/null) || return 1
  case $time in
    '' | *[!0-9]*) return 1 ;;
  esac
  echo "$time"
}

round_is_due() {
  local last_round now
  last_round=$(last_finished_round) || return 0
  now=$(date +%s)
  [ "$last_round" -lt "$ROUND_DUE_IF_LAST_ROUND_BEFORE" ] || [ "$last_round" -gt "$now" ] ||
    [ "$((now - last_round))" -ge "$seconds_between_rounds" ]
}

note_finished_round() {
  local time=$1
  echo "$time" > "$last_finished_round_file.new"
  mv "$last_finished_round_file.new" "$last_finished_round_file"
}

remove_unused_images_and_build_cache_when_due() {
  local started_at job_docker_round_finished=yes
  if ! round_is_due; then
    return 0
  fi
  started_at=$(date +%s)
  remove_unused_images_and_build_cache_of_job_docker || job_docker_round_finished=no
  remove_unused_images_and_build_cache_of_runner_docker
  if [ "$job_docker_round_finished" = yes ]; then
    note_finished_round "$started_at"
  fi
}

remove_unused_images_and_build_cache_when_due
