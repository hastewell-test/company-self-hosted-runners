#!/bin/sh
set -eu

images_folder=${IMAGES_FOLDER:?}
images_loaded_list_file=${IMAGES_LOADED_LIST_FILE:?}
loaded_marker=${DOCKER_DATA_VOLUME_FOLDER:?}/images-loaded

wait_for_docker() {
  until sh /sandbox/check-docker-ready.sh > /dev/null 2>&1; do
    if ! kill -0 "$sandbox_process_id" 2> /dev/null; then
      echo "load-images-into-job-docker: the job's Docker did not start." >&2
      exit 1
    fi
    sleep 1
  done
}

load_images() {
  sh /blocks/listed-image-loader/load-listed-images.sh "$images_folder" "$images_loaded_list_file"
  sh /blocks/listed-image-remover/remove-listed-images.sh "$images_folder/images-to-remove"
  docker image prune --force > /dev/null
  docker image ls --format '{{.Repository}}:{{.Tag}}' | sed 's/^/load-images-into-job-docker: has /'
}

stop_docker() {
  kill -TERM "$sandbox_process_id"
  for _ in $(seq 1 60); do
    pgrep dockerd > /dev/null || break
    sleep 1
  done
  if pgrep dockerd > /dev/null; then
    echo "load-images-into-job-docker: the job's Docker did not stop." >&2
    exit 1
  fi
}

"$@" &
sandbox_process_id=$!
wait_for_docker
rm -f "$loaded_marker"
load_images
stop_docker
touch "$loaded_marker"
