#!/bin/sh
set -eu

: "${1:?}"

until docker info > /dev/null 2>&1; do
  sleep 1
done

docker events --filter type=container --filter event=create \
  --format '{{.Time}} {{.Actor.ID}} {{index .Actor.Attributes "image"}}' |
  while read -r created_at container_id image_name; do
    image_id=$(docker container inspect --format '{{.Image}}' "$container_id" 2> /dev/null) ||
      image_id=$(docker image inspect --format '{{.Id}}' "$image_name" 2> /dev/null) ||
      continue
    for record_file in "$@"; do
      echo "$created_at $image_id" >> "$record_file"
    done
  done
