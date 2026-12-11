#!/bin/sh
set -eu

image_repository=sandbox-volume-tools
volume_tools_folder=/sandbox/volume-tools
programs="/bin/busybox $(command -v git)"

libraries_of_programs() {
  local program
  for program in $programs; do
    ldd "$program" | awk '$2 == "=>" { print $3; next } $1 ~ /^\// { print $1 }'
  done | sort -u
}

digest_of_image_content() {
  local file
  for file in $programs $libraries "$volume_tools_folder/bring-changes-into-volume.sh"; do
    printf '%s %s\n' "$file" "$(sha256sum < "$file")"
  done | sha256sum | cut -d ' ' -f 1
}

copy_into_root_folder() {
  local file=$1 path_in_root_folder=$2
  mkdir -p "$root_folder/$(dirname "$path_in_root_folder")"
  cp -L "$file" "$root_folder/$path_in_root_folder"
}

make_root_folder() {
  local file applet
  root_folder=$(mktemp -d)
  for file in $programs $libraries; do
    copy_into_root_folder "$file" "$file"
  done
  copy_into_root_folder "$volume_tools_folder/bring-changes-into-volume.sh" /bring-changes-into-volume
  for applet in $(/bin/busybox --list); do
    if [ ! -e "$root_folder/bin/$applet" ]; then
      ln -s busybox "$root_folder/bin/$applet"
    fi
  done
  mkdir "$root_folder/volume" "$root_folder/scratch"
}

import_image() {
  make_root_folder
  tar -c -C "$root_folder" . | docker import - "$image" > /dev/null
  rm -rf "$root_folder"
}

libraries=$(libraries_of_programs)
image=$image_repository:$(digest_of_image_content)
if ! docker image inspect "$image" > /dev/null 2>&1; then
  import_image
fi
echo "$image"
