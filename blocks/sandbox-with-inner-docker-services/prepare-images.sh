#!/bin/sh
set -eu

: "${IMAGE_PULL_POLICY:?}" "${INNER_DOCKER_SERVICES_MODE:?}"
images_to_load_once_folder=${IMAGES_TO_LOAD_ONCE_FOLDER:-}
project_only_images_folder=${PROJECT_ONLY_IMAGES_FOLDER:-}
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

load_images_to_load_once() {
  if [ -n "$images_to_load_once_folder" ] && [ -d "$images_to_load_once_folder" ]; then
    if [ -d "$images_to_load_once_folder/saved" ]; then
      load_images_from "$images_to_load_once_folder/saved" ||
        echo "prepare-images: could not load the images in $images_to_load_once_folder." >&2
    fi
    rm -rf "$images_to_load_once_folder"
  fi
}

load_project_only_images() {
  if [ -n "$project_only_images_folder" ] && [ -d "$project_only_images_folder/saved" ]; then
    docker image ls --no-trunc --format '{{.Repository}}:{{.Tag}} {{.ID}}' | grep -v '<none>' \
      > /tmp/image-names-before-project-only || true
    docker image ls --quiet --no-trunc | sort -u > /tmp/image-ids-before-project-only
    load_images_from "$project_only_images_folder/saved" > /dev/null
    docker image ls --quiet --no-trunc | sort -u | comm -13 /tmp/image-ids-before-project-only - \
      > /tmp/project-only-image-ids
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

load_saved_images
load_images_to_load_once
load_project_only_images

if [ "$IMAGE_PULL_POLICY" = always ]; then
  update_images
elif [ "$INNER_DOCKER_SERVICES_MODE" = save-images ]; then
  pull_missing_images
fi

if [ "$INNER_DOCKER_SERVICES_MODE" = save-images ] && [ -d "$images_folder" ]; then
  save_images
fi
