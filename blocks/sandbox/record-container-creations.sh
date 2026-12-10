#!/bin/sh
set -eu

: "${1:?}"

image_of_container() {
  local container_id=$1
  docker container inspect --format '{{.Image}}' "$container_id" 2> /dev/null
}

until docker info > /dev/null 2>&1; do
  sleep 1
done

docker events --filter type=container --filter event=create \
  --format '{{.Time}} {{.Actor.ID}} {{index .Actor.Attributes "image"}}' |
  while read -r created_at container_id image_name; do
    image_id=$(image_of_container "$container_id") &&
      image_digest=$(descriptor-digest-of-image "$image_id") ||
      image_digest=$(descriptor-digest-of-image "$image_name") ||
      continue
    for record_file in "$@"; do
      echo "$created_at $image_digest" >> "$record_file"
    done
  done
