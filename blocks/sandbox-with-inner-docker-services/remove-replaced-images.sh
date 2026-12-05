#!/bin/sh
set -eu

image_ids_now=$(docker image ls --no-trunc --filter dangling=false --format '{{.ID}}')

while read -r image_id_before; do
  if [ -n "$image_id_before" ] && ! echo "$image_ids_now" | grep -qxF "$image_id_before"; then
    docker image rm "$image_id_before" > /dev/null 2>&1 || true
  fi
done
