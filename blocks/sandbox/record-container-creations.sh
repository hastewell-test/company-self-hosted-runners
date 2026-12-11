#!/bin/sh
set -eu

: "${RECORDS_KEEPING_DAYS:?}"
record_file=${1:?}
started_at=$(date +%s)
creations_recorded_between_compactions=1024

log() {
  echo "record-container-creations: $*" >&2
}

wait_for_docker() {
  until docker info > /dev/null 2>&1; do
    sleep 1
  done
}

docker_answers() {
  docker info > /dev/null 2>&1
}

image_of_container() {
  local container_id=$1
  docker container inspect --format '{{.Image}}' "$container_id" 2> /dev/null
}

keep_latest_creation_per_image() {
  keep-latest-record-lines container-creations "$record_file" ||
    log "could not keep only the latest creation per image in $record_file."
}

add_line() {
  local line=$1
  if ! echo "$line" >> "$record_file"; then
    log "could not add a line to $record_file, so this container creation stays unrecorded: $line"
  fi
}

record_creation() {
  local created_at=$1 container_id=$2 image_name=$3 image_id image_digest
  image_id=$(image_of_container "$container_id") &&
    image_digest=$(descriptor-digest-of-image "$image_id") ||
    image_digest=$(descriptor-digest-of-image "$image_name") ||
    return 0
  add_line "$created_at $image_digest"
}

record_each_creation() {
  local last_event_time=$1 recorded_creations=0 created_at container_id image_name
  while read -r created_at container_id image_name; do
    last_event_time=$created_at
    record_creation "$created_at" "$container_id" "$image_name"
    recorded_creations=$((recorded_creations + 1))
    if [ "$recorded_creations" -eq "$creations_recorded_between_compactions" ]; then
      keep_latest_creation_per_image
      recorded_creations=0
    fi
  done
  echo "$last_event_time"
}

record_creations_since() {
  local since=$1
  docker events --since "$since" --filter type=container --filter event=create \
    --format '{{.Time}} {{.Actor.ID}} {{index .Actor.Attributes "image"}}' |
    record_each_creation "$since"
}

record_creations_while_docker_answers() {
  local since=$started_at
  while :; do
    since=$(record_creations_since "$since")
    if ! docker_answers; then
      return
    fi
    log "the stream of Docker's container events ended, so the recorder subscribes again from the time $since."
    sleep 1
  done
}

wait_for_docker
keep_latest_creation_per_image
record_creations_while_docker_answers
