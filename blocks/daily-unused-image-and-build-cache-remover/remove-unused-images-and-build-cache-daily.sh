#!/bin/sh
set -eu

: "${JOB_DOCKER_DATA_VOLUME:?}" "${UNUSED_DAYS:?}" "${MAX_SIZE:?}"
sandbox_block_folder=/blocks/sandbox
helper_project_name=job-docker-image-and-build-cache-removal
record_name=images-of-created-containers-for-image-removal
last_uses_name=last-uses-of-images
helper_exit_code_when_docker_data_is_in_use=75
seconds_between_rounds=$((24 * 60 * 60))
seconds_between_retries=$((60 * 60))
helper_start_log=$(mktemp)

log() {
  echo "remove-unused-images-and-build-cache-daily: $1" >&2
}

start_helper() {
  DOCKER_DATA_VOLUME=$JOB_DOCKER_DATA_VOLUME sh "$sandbox_block_folder/start-sandbox.sh" "$helper_project_name" \
    2> "$helper_start_log"
}

stop_helper() {
  sh "$sandbox_block_folder/stop-sandbox.sh" "$helper_project_name" > /dev/null 2>&1 || true
}

remove_unused_images_and_build_cache_of_runners_docker() {
  if ! remove-unused-images-and-build-cache "/storage/$record_name" "/storage/$last_uses_name" \
    /images/saved-image-ids; then
    log "could not remove the unused images and build cache of the runners' Docker"
  fi
}

remove_unused_images_and_build_cache_in_helper() {
  local container_id=$1 docker_data_folder
  docker_data_folder=$(docker exec "$container_id" docker info --format '{{.DockerRootDir}}') &&
    docker exec --user rootless --env UNUSED_DAYS --env MAX_SIZE "$container_id" \
      remove-unused-images-and-build-cache "$docker_data_folder/$record_name" "$docker_data_folder/$last_uses_name"
}

remove_unused_images_and_build_cache_of_job_docker() {
  local container_id exit_code=0
  if ! docker volume inspect "$JOB_DOCKER_DATA_VOLUME" > /dev/null 2>&1; then
    return 0
  fi
  stop_helper
  container_id=$(start_helper) || exit_code=$?
  if [ "$exit_code" = "$helper_exit_code_when_docker_data_is_in_use" ]; then
    log "a job uses the job Docker, so its unused images and build cache are removed in an hour"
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

wait_until() {
  local time=$1 seconds_left
  seconds_left=$((time - $(date +%s)))
  if [ "$seconds_left" -gt 0 ]; then
    sleep "$seconds_left"
  fi
}

earlier_of() {
  local first=$1 second=$2
  if [ "$first" -lt "$second" ]; then
    echo "$first"
  else
    echo "$second"
  fi
}

remove_unused_images_and_build_cache_daily() {
  local now next_round_of_job_docker next_round_of_runners_docker
  next_round_of_job_docker=$(date +%s)
  next_round_of_runners_docker=$next_round_of_job_docker
  while :; do
    now=$(date +%s)
    if [ "$now" -ge "$next_round_of_job_docker" ]; then
      if remove_unused_images_and_build_cache_of_job_docker; then
        next_round_of_job_docker=$((now + seconds_between_rounds))
      else
        next_round_of_job_docker=$((now + seconds_between_retries))
      fi
    fi
    if [ "$now" -ge "$next_round_of_runners_docker" ]; then
      remove_unused_images_and_build_cache_of_runners_docker
      next_round_of_runners_docker=$((now + seconds_between_rounds))
    fi
    wait_until "$(earlier_of "$next_round_of_job_docker" "$next_round_of_runners_docker")"
  done
}

remove_unused_images_and_build_cache_daily
