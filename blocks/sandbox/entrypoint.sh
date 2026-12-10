#!/bin/sh
set -eu

docker_data_folder=${DOCKER_DATA_FOLDER:-}
docker_data_volume_folder=${DOCKER_DATA_VOLUME_FOLDER:-}
default_docker_data_folder=/home/rootless/.local/share/docker
docker_ready_marker=/run/sandbox-docker-ready
wrong_image_store_marker=/run/sandbox-docker-uses-wrong-image-store
containerd_image_store='["driver-type","io.containerd.snapshotter.v1"]'
script_folder=$(dirname "$0")
docker_process_id=""
stop_requested=no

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
      echo "sandbox: the sandbox's Docker does not use the containerd image store, so the sandbox stops." >&2
      touch "$wrong_image_store_marker"
      kill -TERM "$docker_process_id" 2> /dev/null || true
      ;;
  esac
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

trap stop_docker TERM INT
rm -f "$docker_ready_marker" "$wrong_image_store_marker"

if [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2> /dev/null)" = 1 ]; then
  echo "sandbox: the kernel keeps ordinary users from making user namespaces, which the sandbox's Docker needs." \
    "The limit is lifted on the machine with: sudo sysctl --write kernel.apparmor_restrict_unprivileged_userns=0" >&2
  exit 1
fi

rootless_user_id=$(id -u rootless)

echo "rootless:100000:$SUBUID_AND_SUBGID_COUNT" > /etc/subuid
echo "rootless:100000:$SUBUID_AND_SUBGID_COUNT" > /etc/subgid

sh "$script_folder/prevent-connections-to-local-network.sh" "$rootless_user_id"

ln -sf "/run/user/$rootless_user_id/docker.sock" /run/docker.sock

for command in descriptor-digest-of-image extract-into-folder record-container-creations record-image-pulls \
  remove-all-but-images remove-unused-images-and-build-cache; do
  install --mode 755 "$script_folder/$command.sh" "/usr/local/bin/$command"
done

chown rootless:rootless "$default_docker_data_folder"
if [ -n "$docker_data_volume_folder" ]; then
  chown rootless:rootless "$docker_data_volume_folder"
fi

if [ "${DOCKER_DATA_OUTLIVES_SANDBOX:-no}" = yes ]; then
  exec 9> "${docker_data_volume_folder:?}/sandbox-lock"
  if ! flock --nonblock 9; then
    echo "sandbox: the Docker data is in use by another sandbox, so the sandbox stops." >&2
    exit 75
  fi
fi

if [ "$stop_requested" = yes ]; then
  exit 0
fi
start_docker
check_docker_once_it_answers &
end_with_docker
