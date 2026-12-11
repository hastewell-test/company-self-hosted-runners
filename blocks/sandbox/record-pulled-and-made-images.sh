#!/bin/sh
set -eu

: "${RECORDS_KEEPING_DAYS:?}"
pulled_images_record=${1:?}
made_images_record=${2:?}
started_at=$(date +%s)
images_recorded_between_compactions=1024

log() {
  echo "record-pulled-and-made-images: $1" >&2
}

wait_for_docker() {
  until docker info > /dev/null 2>&1; do
    sleep 1
  done
}

docker_answers() {
  docker info > /dev/null 2>&1
}

layers_of_image() {
  local image=$1 layers
  layers=$(docker image inspect --format '{{join .RootFS.Layers ","}}' "$image" 2> /dev/null) || return 1
  echo "${layers:--}"
}

keep_latest_lines() {
  keep-latest-record-lines pulled-images "$pulled_images_record" ||
    log "could not keep only the latest pull per name in $pulled_images_record."
  keep-latest-record-lines made-images "$made_images_record" ||
    log "could not keep only the latest making or naming per image and name in $made_images_record."
}

add_line() {
  local record_file=$1 line=$2
  if ! echo "$line" >> "$record_file"; then
    log "could not add a line to $record_file, so this image event stays unrecorded: $line"
  fi
}

record_image_event() {
  local happened_at=$1 action=$2 image=$3 name=$4 image_digest layers
  image_digest=$(descriptor-digest-of-image "$image") && layers=$(layers_of_image "$image") || return 0
  case $action in
    pull) add_line "$pulled_images_record" "$happened_at $image_digest $image $layers" ;;
    tag) add_line "$made_images_record" "$happened_at $image_digest ${name:--} $layers" ;;
    create) add_line "$made_images_record" "$happened_at $image_digest - $layers" ;;
  esac
}

record_each_image_event() {
  local last_event_time=$1 recorded_images=0 happened_at action image name
  while read -r happened_at action image name; do
    last_event_time=$happened_at
    record_image_event "$happened_at" "$action" "$image" "$name"
    recorded_images=$((recorded_images + 1))
    if [ "$recorded_images" -eq "$images_recorded_between_compactions" ]; then
      keep_latest_lines
      recorded_images=0
    fi
  done
  echo "$last_event_time"
}

record_image_events_since() {
  local since=$1
  docker events --since "$since" --filter type=image --filter event=pull --filter event=create --filter event=tag \
    --format '{{.Time}} {{.Action}} {{.Actor.ID}} {{index .Actor.Attributes "name"}}' |
    record_each_image_event "$since"
}

record_image_events_while_docker_answers() {
  local since=$started_at
  while :; do
    since=$(record_image_events_since "$since")
    if ! docker_answers; then
      return
    fi
    log "the stream of Docker's image events ended, so the recorder subscribes again from the time $since."
    sleep 1
  done
}

wait_for_docker
keep_latest_lines
record_image_events_while_docker_answers
