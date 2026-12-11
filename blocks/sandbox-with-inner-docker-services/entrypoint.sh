#!/bin/sh
set -eu

: "${INNER_DOCKER_SERVICES_MODE:?}" "${IMAGE_PULL_POLICY:?}" "${USES_COPY_ON_WRITE_STORAGE:?}"
offers_of_the_image_cache_folder=${OFFERS_OF_THE_IMAGE_CACHE_FOLDER:-}
command_before_inner_docker_services=${COMMAND_BEFORE_INNER_DOCKER_SERVICES:-}
script_folder=$(dirname "$0")
started_marker=/run/started
image_preparation_failed_marker=/run/image-preparation-failed
problems_since_file=/run/problems-since
checked_since_start_marker=/run/checked-since-start
images_named_before_file=/storage/images-named-before
compose_command="docker compose --project-directory /inner-docker-services"

log() {
  echo "sandbox-with-inner-docker-services: $*" >&2
}

fail_unless_settings_are_valid() {
  case $INNER_DOCKER_SERVICES_MODE in
    keep-running | run-to-the-end) ;;
    *)
      log "the setting INNER_DOCKER_SERVICES_MODE is neither keep-running nor run-to-the-end:" \
        "$INNER_DOCKER_SERVICES_MODE"
      exit 1
      ;;
  esac
  case $IMAGE_PULL_POLICY in
    always | missing | never) ;;
    *)
      log "the setting IMAGE_PULL_POLICY is none of always, missing and never: $IMAGE_PULL_POLICY"
      exit 1
      ;;
  esac
  case $USES_COPY_ON_WRITE_STORAGE in
    yes | no) ;;
    *)
      log "the setting USES_COPY_ON_WRITE_STORAGE is neither yes nor no: $USES_COPY_ON_WRITE_STORAGE"
      exit 1
      ;;
  esac
  if [ -n "$offers_of_the_image_cache_folder" ] && {
    [ -z "${NAME_IN_OFFERS_OF_THE_IMAGE_CACHE:-}" ] || [ -z "${IMAGES_GIVEN_BY_THE_IMAGE_CACHE_LIST_FILE:-}" ] ||
      [ -z "${OFFER_LOADED_FROM_THE_IMAGE_CACHE_FILE:-}" ] || [ -z "${PULLED_IMAGES_RECORD_FILE:-}" ] ||
      [ -z "${MADE_IMAGES_RECORD_FILE:-}" ]
  }; then
    log "the settings NAME_IN_OFFERS_OF_THE_IMAGE_CACHE, IMAGES_GIVEN_BY_THE_IMAGE_CACHE_LIST_FILE," \
      "OFFER_LOADED_FROM_THE_IMAGE_CACHE_FILE, PULLED_IMAGES_RECORD_FILE and MADE_IMAGES_RECORD_FILE are not all set," \
      "but OFFERS_OF_THE_IMAGE_CACHE_FOLDER is."
    exit 1
  fi
}

prepare_storage() {
  if [ "$USES_COPY_ON_WRITE_STORAGE" = yes ]; then
    sh "$script_folder/mount-copy-on-write-storage.sh"
  fi
  chown rootless:rootless /storage
}

wait_for_docker() {
  until su rootless -c "sh /sandbox/check-docker-ready.sh" > /dev/null 2>&1; do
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
  local exit_code_of_the_stop=$1
  if [ -n "${sandbox_process_id:-}" ]; then
    stop_inner_docker_services
    kill -TERM "$sandbox_process_id"
    wait "$sandbox_process_id"
  fi
  if [ "$INNER_DOCKER_SERVICES_MODE" = keep-running ]; then
    exit 0
  fi
  if [ "$work_has_ended" = yes ]; then
    exit "${exit_code:-0}"
  fi
  log "the sandbox was stopped before its work had ended, so it ends with a failure."
  exit "$exit_code_of_the_stop"
}

note_named_images() {
  su rootless -c "sh $script_folder/note-named-images.sh $images_named_before_file"
}

remove_replaced_images() {
  su rootless -c "sh $script_folder/remove-replaced-images.sh $images_named_before_file"
}

run_image_preparation() {
  local way_to_run=$1
  su rootless -c 'exec sh "$1/prepare-images.sh" "$2"' sh "$script_folder" "$way_to_run" &
  wait $!
}

note_failed_image_preparation() {
  exit_code=$1
  touch "$image_preparation_failed_marker"
}

give_images_offered_by_the_image_cache() {
  sh "$script_folder/give-images-offered-by-the-image-cache.sh" &
  wait $! || log "could not give the images offered by the image cache, so the sandbox goes on without them."
}

prepare_images() {
  run_image_preparation load-saved-images || {
    note_failed_image_preparation $?
    return
  }
  if [ -n "$offers_of_the_image_cache_folder" ]; then
    give_images_offered_by_the_image_cache
  fi
  run_image_preparation prepare-project-images || note_failed_image_preparation $?
}

create_project() {
  local pull_option=""
  if [ "$IMAGE_PULL_POLICY" = never ]; then
    pull_option="--pull never"
  fi
  su rootless -c "$compose_command create $pull_option" &
  wait $!
}

list_inner_service_container_endings() {
  su rootless -c "$compose_command ps --all --orphans=false --format '{{.Name}} {{.State}} {{.ExitCode}}'"
}

note_inner_services_that_did_not_succeed() {
  local container_endings container state container_exit_code first_failed_exit_code="" any_failed=no
  if ! container_endings=$(list_inner_service_container_endings); then
    log "could not read how the inner Docker services ended, so the sandbox ends with a failure."
    exit_code=1
    return
  fi
  while read -r container state container_exit_code; do
    if [ -n "$container" ] && { [ "$state" != exited ] || [ "$container_exit_code" != 0 ]; }; then
      log "the inner Docker service container $container ended as $state with exit code $container_exit_code," \
        "so the sandbox ends with a failure."
      any_failed=yes
      if [ "$container_exit_code" != 0 ]; then
        first_failed_exit_code=${first_failed_exit_code:-$container_exit_code}
      fi
    fi
  done << CONTAINER_ENDINGS
$container_endings
CONTAINER_ENDINGS
  if [ "$any_failed" = yes ]; then
    exit_code=${first_failed_exit_code:-1}
  fi
}

run_created_project_to_the_end() {
  note_named_images
  su rootless -c "$compose_command up --no-build" &
  if wait $!; then
    note_inner_services_that_did_not_succeed
  else
    exit_code=$?
  fi
}

remove_project_with_its_anonymous_volumes() {
  su rootless -c "$compose_command rm --force --stop --volumes"
  su rootless -c "$compose_command down"
}

run_project_to_the_end() {
  if create_project; then
    remove_replaced_images
    run_created_project_to_the_end
  else
    exit_code=$?
  fi
  remove_project_with_its_anonymous_volumes
  remove_replaced_images
}

start_project() {
  create_project
  remove_replaced_images
  note_named_images
  su rootless -c "$compose_command up --detach --no-build"
  until ! su rootless -c "$compose_command ps --format '{{.Health}}'" | grep -q starting; do
    sleep 1
  done
  remove_replaced_images
}

run_command_before_inner_docker_services() {
  su rootless -c "$command_before_inner_docker_services" &
  wait $! || log "the command before the inner Docker services failed," \
    "so the services start without what it would have done."
}

set_up_inner_docker_services() {
  wait_for_docker
  stop_services_started_by_docker_itself
  note_named_images
  prepare_images
  if [ -n "$command_before_inner_docker_services" ]; then
    run_command_before_inner_docker_services
  fi
  case $INNER_DOCKER_SERVICES_MODE in
    run-to-the-end) run_project_to_the_end ;;
    keep-running) start_project ;;
  esac
}

fail_unless_settings_are_valid
work_has_ended=no
trap 'stop_sandbox 143' TERM
trap 'stop_sandbox 130' INT
rm -f "$started_marker" "$image_preparation_failed_marker" "$problems_since_file" "$checked_since_start_marker"
prepare_storage

"$@" &
sandbox_process_id=$!

if [ -f /inner-docker-services/compose.yaml ]; then
  set_up_inner_docker_services
fi
touch "$started_marker"

if [ "$INNER_DOCKER_SERVICES_MODE" != keep-running ]; then
  work_has_ended=yes
  kill -TERM "$sandbox_process_id"
fi
wait "$sandbox_process_id"
exit "${exit_code:-0}"
