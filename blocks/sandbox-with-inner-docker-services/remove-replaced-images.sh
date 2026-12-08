#!/bin/sh
set -eu

images_named_before_file=$1
image_names_before_project_only_file=/tmp/image-names-before-project-only
project_only_image_ids_file=/tmp/project-only-image-ids

is_project_only_image() {
  local name=$1 image_id
  image_id=$(docker image inspect --format '{{.Id}}' "$name" 2> /dev/null) &&
    grep -qxF "$image_id" "$project_only_image_ids_file"
}

image_ids_whose_names_project_only_images_borrow() {
  local name image_id
  if [ -f "$image_names_before_project_only_file" ] && [ -f "$project_only_image_ids_file" ]; then
    while read -r name image_id; do
      if is_project_only_image "$name"; then
        echo "$image_id"
      fi
    done < "$image_names_before_project_only_file"
  fi
}

image_ids_named_now() {
  docker image ls --no-trunc --filter dangling=false --format '{{.ID}}'
}

image_exists() {
  local image_id=$1
  docker image inspect "$image_id" > /dev/null 2>&1
}

keep_listed() {
  local image_id=$1
  echo "$image_id" >> "$images_named_before_file.new"
}

remove_image_or_keep_it_listed() {
  local image_id=$1
  if ! docker image rm "$image_id" > /dev/null 2>&1 && image_exists "$image_id"; then
    keep_listed "$image_id"
  fi
}

is_in() {
  local image_ids=$1 image_id=$2
  echo "$image_ids" | grep -qxF "$image_id"
}

named_image_ids=$(image_ids_named_now)
borrowed_image_ids=$(image_ids_whose_names_project_only_images_borrow)
: > "$images_named_before_file.new"
while read -r image_id_before; do
  if [ -z "$image_id_before" ] || is_in "$named_image_ids" "$image_id_before"; then
    continue
  elif is_in "$borrowed_image_ids" "$image_id_before"; then
    keep_listed "$image_id_before"
  else
    remove_image_or_keep_it_listed "$image_id_before"
  fi
done < "$images_named_before_file"
if [ -s "$images_named_before_file.new" ]; then
  mv "$images_named_before_file.new" "$images_named_before_file"
else
  rm -f "$images_named_before_file.new" "$images_named_before_file"
fi
