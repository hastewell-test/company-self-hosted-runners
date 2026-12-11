#!/bin/sh
set -eu

images_named_before_file=$1
script_folder=$(dirname "$0")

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
borrowed_image_ids=$(sh "$script_folder/project-only-images.sh" borrowed-image-ids)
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
