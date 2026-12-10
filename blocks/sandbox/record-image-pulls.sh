#!/bin/sh
set -eu

record_file=${1:?}
since=$(date +%s)

write_digests_of_images_docker_has() {
  local image_digests_file=$1 image_ids image_id
  image_ids=$(docker image ls --all --quiet --no-trunc) || return 1
  for image_id in $(echo "$image_ids" | sort -u); do
    descriptor-digest-of-image "$image_id" || true
  done > "$image_digests_file"
}

keep_only_images_that_docker_still_has() {
  local image_digests
  if [ ! -f "$record_file" ]; then
    return
  fi
  image_digests=$(mktemp)
  if ! write_digests_of_images_docker_has "$image_digests"; then
    rm -f "$image_digests"
    return
  fi
  awk '
    FILENAME == ARGV[1] { present[$1] = 1; next }
    $2 in present { last_line[$2] = $0 }
    END { for (image in last_line) print last_line[image] }
  ' "$image_digests" "$record_file" > "$record_file.new"
  mv "$record_file.new" "$record_file"
  rm -f "$image_digests"
}

until docker info > /dev/null 2>&1; do
  sleep 1
done

keep_only_images_that_docker_still_has

docker events --since "$since" --filter type=image --filter event=pull --format '{{.Time}} {{.Actor.ID}}' |
  while read -r pulled_at image_name; do
    image_digest=$(descriptor-digest-of-image "$image_name") || continue
    echo "$pulled_at $image_digest" >> "$record_file"
  done
