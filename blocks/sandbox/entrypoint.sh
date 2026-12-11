#!/bin/sh
set -eu

docker_data_folder=${DOCKER_DATA_FOLDER:-}
docker_data_volume_folder=${DOCKER_DATA_VOLUME_FOLDER:-}
container_creations_record_file=${CONTAINER_CREATIONS_RECORD_FILE:-}
pulled_images_record_file=${PULLED_IMAGES_RECORD_FILE:-}
made_images_record_file=${MADE_IMAGES_RECORD_FILE:-}
records_keeping_days=${RECORDS_KEEPING_DAYS:-}
docker_data_outlives_sandbox=${DOCKER_DATA_OUTLIVES_SANDBOX:-no}
default_docker_data_folder=/home/rootless/.local/share/docker
docker_ready_marker=/run/sandbox-docker-ready
wrong_image_store_marker=/run/sandbox-docker-uses-wrong-image-store
containerd_image_store='["driver-type","io.containerd.snapshotter.v1"]'
script_folder=$(dirname "$0")
docker_process_id=""
stop_requested=no

log() {
  echo "sandbox: $*" >&2
}

fail_unless_settings_are_valid() {
  case $docker_data_outlives_sandbox in
    yes | no) ;;
    *)
      log "the setting DOCKER_DATA_OUTLIVES_SANDBOX is neither yes nor no: $docker_data_outlives_sandbox"
      exit 1
      ;;
  esac
  if [ "${pulled_images_record_file:+set}" != "${made_images_record_file:+set}" ]; then
    log "only one of the settings PULLED_IMAGES_RECORD_FILE and MADE_IMAGES_RECORD_FILE is set," \
      "but the sandbox needs both or neither."
    exit 1
  fi
  if [ -n "$container_creations_record_file$pulled_images_record_file" ] && [ -z "$records_keeping_days" ]; then
    log "the setting RECORDS_KEEPING_DAYS is empty, but the sandbox keeps records."
    exit 1
  fi
}

stop_docker() {
  stop_requested=yes
  if [ -n "$docker_process_id" ]; then
    kill -TERM "$docker_process_id" 2> /dev/null || true
  fi
}

start_docker() {
  export TINI_SUBREAPER=1
  su rootless -c 'exec dockerd-entrypoint.sh dockerd ${1:+--data-root "$1"}' sh "$docker_data_folder" &
  docker_process_id=$!
  if [ "$stop_requested" = yes ]; then
    stop_docker
  fi
}

check_docker_once_it_answers() {
  local driver_status
  until driver_status=$(su rootless -c "docker info --format '{{json .DriverStatus}}'" 2> /dev/null); do
    kill -0 "$docker_process_id" 2> /dev/null || return 0
    sleep 1
  done
  case $driver_status in
    *"$containerd_image_store"*)
      touch "$docker_ready_marker"
      ;;
    *)
      log "the sandbox's Docker does not use the containerd image store, so the sandbox stops."
      touch "$wrong_image_store_marker"
      kill -TERM "$docker_process_id" 2> /dev/null || true
      ;;
  esac
}

record_container_creations() {
  su rootless -c 'exec record-container-creations "$1"' sh "$container_creations_record_file" &
}

record_pulled_and_made_images() {
  su rootless -c 'exec record-pulled-and-made-images "$1" "$2"' sh \
    "$pulled_images_record_file" "$made_images_record_file" &
}

start_recorders() {
  if [ -n "$container_creations_record_file" ]; then
    record_container_creations
  fi
  if [ -n "$pulled_images_record_file" ]; then
    record_pulled_and_made_images
  fi
}

end_with_docker() {
  local exit_code
  while :; do
    exit_code=0
    wait "$docker_process_id" || exit_code=$?
    if ! kill -0 "$docker_process_id" 2> /dev/null; then
      break
    fi
  done
  if [ -f "$wrong_image_store_marker" ]; then
    exit 1
  fi
  exit "$exit_code"
}

fail_unless_settings_are_valid
trap stop_docker TERM INT
rm -f "$docker_ready_marker" "$wrong_image_store_marker"

if [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2> /dev/null)" = 1 ]; then
  log "the kernel keeps ordinary users from making user namespaces, which the sandbox's Docker needs." \
    "The limit is lifted on the machine with: sudo sysctl --write kernel.apparmor_restrict_unprivileged_userns=0"
  exit 1
fi

rootless_user_id=$(id -u rootless)

echo "rootless:100000:$SUBUID_AND_SUBGID_COUNT" > /etc/subuid
echo "rootless:100000:$SUBUID_AND_SUBGID_COUNT" > /etc/subgid

sh "$script_folder/prevent-connections-to-local-network.sh" "$rootless_user_id"

ln -sf "/run/user/$rootless_user_id/docker.sock" /run/docker.sock

for command in descriptor-digest-of-image keep-latest-record-lines record-container-creations \
  record-pulled-and-made-images remove-all-but-images remove-unused-images-and-build-cache; do
  install --mode 755 "$script_folder/$command.sh" "/usr/local/bin/$command"
done
install --mode 755 "$script_folder/volume-tools/make-volume-tools-image.sh" /usr/local/bin/make-volume-tools-image

chown rootless:rootless "$default_docker_data_folder"
if [ -n "$docker_data_volume_folder" ]; then
  chown rootless:rootless "$docker_data_volume_folder"
fi

if [ "$docker_data_outlives_sandbox" = yes ]; then
  exec 9< "${docker_data_volume_folder:?}"
  if ! flock --nonblock 9; then
    log "the Docker data is in use by another sandbox, so the sandbox stops."
    exit 75
  fi
fi

if [ "$stop_requested" = yes ]; then
  exit 0
fi
start_docker
check_docker_once_it_answers &
start_recorders
end_with_docker
