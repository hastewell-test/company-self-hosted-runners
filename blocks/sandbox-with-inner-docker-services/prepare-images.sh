#!/bin/sh
set -eu

: "${IMAGE_PULL_POLICY:?}" "${INNER_DOCKER_SERVICES_MODE:?}"
images_to_load_once_folder=${IMAGES_TO_LOAD_ONCE_FOLDER:-}
project_only_images_folder=${PROJECT_ONLY_IMAGES_FOLDER:-}
compose_command="docker compose --project-directory /inner-docker-services"

load_images_from() {
  tar --directory "$1" --create . | docker load --quiet
}

load_saved_images() {
  if [ -d /images/saved ]; then
    load_images_from /images/saved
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

pull_missing_and_build_images() {
  $compose_command pull --ignore-buildable --policy missing --quiet
  $compose_command build --quiet
}

pull_missing_images() {
  local image
  for image in $(project_images); do
    docker image inspect "$image" > /dev/null 2>&1 || docker pull --quiet "$image" > /dev/null || true
  done
}

save_images() {
  local images image image_ids
  images=$(project_images)
  for image in $images; do
    if ! docker image inspect "$image" > /dev/null 2>&1; then
      echo "prepare-images: could not pull the image $image and has no saved copy of it," \
        "so the sandbox stops and tries again when it starts next." >&2
      exit 1
    fi
  done
  image_ids=$(for image in $images; do docker image inspect --format "$image {{.Id}}" "$image"; done)
  if [ "$image_ids" != "$(cat /images/saved-image-ids 2> /dev/null)" ]; then
    rm -f /images/saved-image-ids
    rm -rf /images/saved /images/saved.new
    mkdir /images/saved.new
    docker save $images | tar --directory /images/saved.new --extract
    mv /images/saved.new /images/saved
    echo "$image_ids" > /images/saved-image-ids
  fi
}

load_saved_images
load_images_to_load_once
load_project_only_images

if [ "$IMAGE_PULL_POLICY" = always ]; then
  update_images
elif [ "$INNER_DOCKER_SERVICES_MODE" = prepare-images ]; then
  pull_missing_and_build_images
elif [ "$INNER_DOCKER_SERVICES_MODE" = save-images ]; then
  pull_missing_images
fi

if [ "$INNER_DOCKER_SERVICES_MODE" = save-images ] && [ -d /images ]; then
  save_images
fi
