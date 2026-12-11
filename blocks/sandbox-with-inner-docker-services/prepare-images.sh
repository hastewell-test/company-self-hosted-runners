#!/bin/sh
set -eu

: "${IMAGE_PULL_POLICY:?}" "${INNER_DOCKER_SERVICES_MODE:?}"
way_to_run=${1:?}
project_only_images_folder=${PROJECT_ONLY_IMAGES_FOLDER:-}
script_folder=$(dirname "$0")
images_folder=/images
saved_images_folder=$images_folder/saved
saved_image_digests_file=$images_folder/saved-image-digests
compose_command="docker compose --project-directory /inner-docker-services"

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

load_project_only_images() {
  if [ -n "$project_only_images_folder" ] && [ -d "$project_only_images_folder/saved" ]; then
    sh "$script_folder/project-only-images.sh" load "$project_only_images_folder/saved"
  fi
}

project_images() {
  $compose_command config --images | sort -u
}

update_images() {
  $compose_command pull --ignore-buildable --ignore-pull-failures --quiet
  $compose_command build --pull --quiet ||
    echo "prepare-images: could not build the newest versions of the images," \
      "so the sandbox goes on with those it has." >&2
}

pull_missing_images() {
  local image
  for image in $(project_images); do
    docker image inspect "$image" > /dev/null 2>&1 || docker pull --quiet "$image" > /dev/null || true
  done
}

save_images() {
  local images image image_digest image_digests
  images=$(project_images)
  for image in $images; do
    if ! docker image inspect "$image" > /dev/null 2>&1; then
      echo "prepare-images: could not pull the image $image and has no saved copy of it," \
        "so the sandbox stops and tries again when it starts next." >&2
      exit 1
    fi
  done
  image_digests=$(
    for image in $images; do
      image_digest=$(descriptor-digest-of-image "$image") || exit 1
      echo "$image $image_digest"
    done
  )
  if [ "$image_digests" != "$(cat "$saved_image_digests_file" 2> /dev/null)" ]; then
    rm -f "$saved_image_digests_file"
    rm -rf "$saved_images_folder" "$saved_images_folder.new"
    mkdir "$saved_images_folder.new"
    docker save $images | tar --directory "$saved_images_folder.new" --extract
    mv "$saved_images_folder.new" "$saved_images_folder"
    echo "$image_digests" > "$saved_image_digests_file"
  fi
}

prepare_project_images() {
  load_project_only_images
  if [ "$IMAGE_PULL_POLICY" = always ]; then
    update_images
  elif [ "$INNER_DOCKER_SERVICES_MODE" = save-images ]; then
    pull_missing_images
  fi
  if [ "$INNER_DOCKER_SERVICES_MODE" = save-images ] && [ -d "$images_folder" ]; then
    save_images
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
