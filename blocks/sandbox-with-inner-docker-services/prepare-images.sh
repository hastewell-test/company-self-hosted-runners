#!/bin/sh
set -eu

: "${IMAGE_PULL_POLICY:?}" "${INNER_DOCKER_SERVICES_FOLDER:?}"
way_to_run=${1:?}
images_folder=/images
saved_images_folder=$images_folder/saved
saved_image_digests_file=$images_folder/saved-image-digests
compose_command="docker compose --project-directory $INNER_DOCKER_SERVICES_FOLDER"

load_images_from() {
  tar --directory "$1" --create . | docker load --quiet
}

docker_has_saved_images() {
  local image saved_image_digest
  [ -f "$saved_image_digests_file" ] || return 1
  while read -r image saved_image_digest; do
    [ "$(descriptor-digest-of-image "$image")" = "$saved_image_digest" ] || return 1
  done < "$saved_image_digests_file"
}

load_saved_images() {
  if [ -d "$saved_images_folder" ] && ! docker_has_saved_images; then
    load_images_from "$saved_images_folder"
  fi
}

update_images() {
  $compose_command pull --ignore-buildable --ignore-pull-failures --quiet
  $compose_command build --pull --quiet ||
    echo "prepare-images: could not build the newest versions of the images," \
      "so the sandbox goes on with those it has." >&2
}

prepare_project_images() {
  if [ "$IMAGE_PULL_POLICY" = always ]; then
    update_images
  fi
}

case $way_to_run in
  load-saved-images) load_saved_images ;;
  prepare-project-images) prepare_project_images ;;
  *)
    echo "prepare-images: the way to run is neither load-saved-images nor prepare-project-images: $way_to_run" >&2
    exit 1
    ;;
esac
