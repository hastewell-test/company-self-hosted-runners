#!/bin/sh
set -eu

volume=${VOLUME_KEPT_IN_STORAGE:?}
folder=/storage/${FOLDER_OF_VOLUME_KEPT_IN_STORAGE:?}
wanted_definition="local device=$folder o=bind type=none"

log() {
  echo "bring-volume-kept-in-storage-to-its-definition: $*" >&2
}

docker_as_rootless() {
  su rootless -c 'exec docker "$@"' -- sh "$@" < /dev/null
}

volume_exists() {
  local names
  names=$(docker_as_rootless volume ls --quiet) || {
    log "could not list the volumes of the sandbox's Docker."
    exit 1
  }
  printf '%s\n' "$names" | grep -qxF -- "$volume"
}

volume_is_as_defined() {
  local definition
  definition=$(
    docker_as_rootless volume inspect \
      --format '{{ .Driver }}{{ range $option, $value := .Options }} {{ $option }}={{ $value }}{{ end }}' "$volume"
  ) || {
    log "could not read how the volume $volume is defined."
    exit 1
  }
  [ "$definition" = "$wanted_definition" ] && [ -d "$folder" ]
}

remove_volume_with_another_definition() {
  if ! docker_as_rootless volume rm "$volume" > /dev/null; then
    log "could not remove the volume $volume, which does not keep its data in $folder."
    exit 1
  fi
}

make_empty_folder() {
  if [ -d "$folder" ]; then
    find "$folder" -mindepth 1 -maxdepth 1 -exec rm -rf {} +
  else
    install -d -o rootless -g rootless -m 755 "$folder"
  fi
}

make_volume() {
  make_empty_folder
  docker_as_rootless volume create --driver local --opt type=none --opt o=bind --opt "device=$folder" "$volume" \
    > /dev/null
}

if ! volume_exists; then
  make_volume
elif ! volume_is_as_defined; then
  remove_volume_with_another_definition
  make_volume
  log "made the volume $volume anew with its data in $folder, so the data it held before is dropped."
fi
