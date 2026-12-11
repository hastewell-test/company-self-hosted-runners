#!/bin/sh
set -eu

images_folder=${1:?}
images_loaded_list_file=${2:?}
images_list_file=$images_folder/images
layouts_folder=$images_folder/layouts

log() {
  echo "load-listed-images: $*" >&2
}

load_layout() {
  local layout_folder=$1
  (
    set -o pipefail
    tar --create --directory "$layout_folder" . | docker load --quiet > /dev/null
  )
}

docker_holds() {
  local digest=$1 reference=$2
  [ "$(sh /blocks/sandbox/descriptor-digest-of-image.sh "$reference")" = "$digest" ]
}

load_each_listed_image() {
  local digest reference layout
  while read -r digest reference layout; do
    if [ -z "$layout" ]; then
      continue
    fi
    if load_layout "$layouts_folder/$layout" < /dev/null && docker_holds "$digest" "$reference" < /dev/null; then
      echo "$digest $reference"
    else
      log "could not load the image $reference ($digest), so the Docker goes on without it."
    fi
  done < "$images_list_file"
}

write_images_loaded() {
  if [ -f "$images_list_file" ]; then
    load_each_listed_image
  fi > "$images_loaded_list_file.new"
  mv "$images_loaded_list_file.new" "$images_loaded_list_file"
}

write_images_loaded
