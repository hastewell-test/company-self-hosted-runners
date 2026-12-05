#!/bin/sh
set -eu

record_file=${1:?}
since=$(date +%s)

keep_only_images_that_docker_still_has() {
  local image_ids
  if [ ! -f "$record_file" ]; then
    return
  fi
  image_ids=$(mktemp)
  if ! docker image ls --all --quiet --no-trunc > "$image_ids"; then
    rm -f "$image_ids"
    return
  fi
  awk '
    FILENAME == ARGV[1] { present[$1] = 1; next }
    $2 in present { last_line[$2] = $0 }
    END { for (image in last_line) print last_line[image] }
  ' "$image_ids" "$record_file" > "$record_file.new"
  mv "$record_file.new" "$record_file"
  rm -f "$image_ids"
}

until docker info > /dev/null 2>&1; do
  sleep 1
done

keep_only_images_that_docker_still_has

docker events --since "$since" --filter type=image --filter event=pull --format '{{.Time}} {{.Actor.ID}}' |
  while read -r pulled_at image_name; do
    image_id=$(docker image inspect --format '{{.Id}}' "$image_name" 2> /dev/null) || continue
    echo "$pulled_at $image_id" >> "$record_file"
  done
