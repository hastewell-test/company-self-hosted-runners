#!/bin/sh
set -eu

: "${INNER_DOCKER_SERVICES_MODE:?}" "${IMAGE_PULL_POLICY:?}" "${USES_COPY_ON_WRITE_STORAGE:?}"
container_creation_record_files=${CONTAINER_CREATION_RECORD_FILES:-}
image_pull_record_file=${IMAGE_PULL_RECORD_FILE:-}
command_once_started=${COMMAND_ONCE_STARTED:-}
script_folder=$(dirname "$0")
started_marker=/run/started
image_preparation_failed_marker=/run/image-preparation-failed
problems_since_file=/run/problems-since
checked_since_start_marker=/run/checked-since-start
compose_command="docker compose --project-directory /inner-docker-services"

case $INNER_DOCKER_SERVICES_MODE in
  keep-running | run-to-the-end | prepare-images | save-images) ;;
  *)
    echo "sandbox-with-inner-docker-services: the setting INNER_DOCKER_SERVICES_MODE is none of keep-running," \
      "run-to-the-end, prepare-images and save-images: $INNER_DOCKER_SERVICES_MODE" >&2
    exit 1
    ;;
esac

prepare_storage() {
  if [ "$USES_COPY_ON_WRITE_STORAGE" = yes ]; then
    sh "$script_folder/mount-copy-on-write-storage.sh"
  fi
  chown rootless:rootless /storage /home/rootless/.local/share/docker
  if [ "$INNER_DOCKER_SERVICES_MODE" = save-images ] && [ -d /images ]; then
    chown rootless:rootless /images
  fi
}

wait_for_docker() {
  until su rootless -c "docker info" > /dev/null 2>&1; do
    kill -0 "$sandbox_process_id"
    sleep 1
  done
}

stop_services_started_by_docker_itself() {
  su rootless -c "$compose_command stop"
}

stop_inner_docker_services() {
  if [ -f /inner-docker-services/compose.yaml ] && su rootless -c "docker info" > /dev/null 2>&1; then
    su rootless -c "$compose_command stop" || true
  fi
}

stop_sandbox() {
  if [ -n "${sandbox_process_id:-}" ]; then
    stop_inner_docker_services
    kill -TERM "$sandbox_process_id"
    wait "$sandbox_process_id"
  fi
  exit 0
}

prepare_images() {
  su rootless -c "sh $script_folder/prepare-images.sh" &
  wait $! || {
    exit_code=$?
    touch "$image_preparation_failed_marker"
  }
}

run_project_to_the_end() {
  su rootless -c "$compose_command up" &
  wait $! || exit_code=$?
  su rootless -c "$compose_command down"
  su rootless -c "sh $script_folder/remove-project-only-images.sh"
}

start_project() {
  su rootless -c "$compose_command up --detach"
  until ! su rootless -c "$compose_command ps --format '{{.Health}}'" | grep -q starting; do
    sleep 1
  done
}

record_container_creations() {
  su rootless -c "record-container-creations $container_creation_record_files" &
}

record_image_pulls() {
  su rootless -c "record-image-pulls $image_pull_record_file" &
}

run_command_once_started() {
  su rootless -c "$command_once_started" &
}

set_up_inner_docker_services() {
  local image_ids_before
  wait_for_docker
  stop_services_started_by_docker_itself
  if [ -n "$container_creation_record_files" ]; then
    record_container_creations
  fi
  if [ -n "$image_pull_record_file" ]; then
    record_image_pulls
  fi
  image_ids_before=$(su rootless -c "docker image ls --no-trunc --filter dangling=false --format '{{.ID}}'")
  prepare_images
  case $INNER_DOCKER_SERVICES_MODE in
    run-to-the-end) run_project_to_the_end ;;
    keep-running) start_project ;;
  esac
  echo "$image_ids_before" | su rootless -c "sh $script_folder/remove-replaced-images.sh"
}

trap stop_sandbox TERM INT
rm -f "$started_marker" "$image_preparation_failed_marker" "$problems_since_file" "$checked_since_start_marker" \
  /tmp/project-only-image-ids /tmp/image-names-before-project-only
prepare_storage

"$@" &
sandbox_process_id=$!

if [ -f /inner-docker-services/compose.yaml ]; then
  set_up_inner_docker_services
fi
touch "$started_marker"
if [ -n "$command_once_started" ]; then
  run_command_once_started
fi

if [ "$INNER_DOCKER_SERVICES_MODE" != keep-running ]; then
  kill -TERM "$sandbox_process_id"
fi
wait "$sandbox_process_id"
exit "${exit_code:-0}"
