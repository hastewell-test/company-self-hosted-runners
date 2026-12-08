#!/bin/sh
set -eu

images_named_before_file=$1

image_ids_named_now=$(docker image ls --no-trunc --filter dangling=false --format '{{.ID}}')
{
  if [ -f "$images_named_before_file" ]; then
    cat "$images_named_before_file"
  fi
  echo "$image_ids_named_now"
} | sort -u > "$images_named_before_file.new"
mv "$images_named_before_file.new" "$images_named_before_file"
