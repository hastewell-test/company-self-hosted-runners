#!/bin/sh
set -eu

way_to_run=${1:?}
image_names_before_project_only_file=/tmp/image-names-before-project-only
image_ids_before_project_only_file=/tmp/image-ids-before-project-only
project_only_image_ids_file=/tmp/project-only-image-ids

image_ids() {
  docker image ls --quiet --no-trunc | sort -u
}

load() {
  local saved_folder=$1
  docker image ls --no-trunc --format '{{.Repository}}:{{.Tag}} {{.ID}}' | grep -v '<none>' \
    > "$image_names_before_project_only_file" || true
  image_ids > "$image_ids_before_project_only_file"
  tar --directory "$saved_folder" --create . | docker load --quiet > /dev/null
  image_ids | comm -13 "$image_ids_before_project_only_file" - > "$project_only_image_ids_file"
}

is_project_only_image() {
  local name=$1 image_id
  image_id=$(docker image inspect --format '{{.Id}}' "$name" 2> /dev/null) &&
    grep -qxF "$image_id" "$project_only_image_ids_file"
}

names_that_project_only_images_borrow() {
  local name image_id
  if [ -f "$image_names_before_project_only_file" ] && [ -f "$project_only_image_ids_file" ]; then
    while read -r name image_id; do
      if is_project_only_image "$name"; then
        echo "$name $image_id"
      fi
    done < "$image_names_before_project_only_file"
  fi
}

borrowed_image_ids() {
  names_that_project_only_images_borrow | cut -d " " -f 2
}

give_back_borrowed_names() {
  local borrowed_names=$1 name image_id
  echo "$borrowed_names" | while read -r name image_id; do
    if [ -n "$name" ] && ! docker image inspect "$name" > /dev/null 2>&1; then
      docker tag "$image_id" "$name"
    fi
  done
}

remove() {
  local borrowed_names
  borrowed_names=$(names_that_project_only_images_borrow)
  if [ -s "$project_only_image_ids_file" ]; then
    xargs docker image rm < "$project_only_image_ids_file" > /dev/null
  fi
  give_back_borrowed_names "$borrowed_names"
}

forget() {
  rm -f "$image_names_before_project_only_file" "$image_ids_before_project_only_file" "$project_only_image_ids_file"
}

case $way_to_run in
  load) load "${2:?}" ;;
  borrowed-image-ids) borrowed_image_ids ;;
  remove) remove ;;
  forget) forget ;;
  *)
    echo "project-only-images: the way to run is none of load, borrowed-image-ids, remove and forget: $way_to_run" >&2
    exit 1
    ;;
esac
