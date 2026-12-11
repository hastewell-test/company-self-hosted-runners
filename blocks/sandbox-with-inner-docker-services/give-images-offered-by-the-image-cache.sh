#!/bin/sh
set -eu

offers_folder=${OFFERS_OF_THE_IMAGE_CACHE_FOLDER:?}
name_in_offers=${NAME_IN_OFFERS_OF_THE_IMAGE_CACHE:?}
given_images_list_file=${IMAGES_GIVEN_BY_THE_IMAGE_CACHE_LIST_FILE:?}
offer_loaded_file=${OFFER_LOADED_FROM_THE_IMAGE_CACHE_FILE:?}
pulled_images_record_file=${PULLED_IMAGES_RECORD_FILE:?}
made_images_record_file=${MADE_IMAGES_RECORD_FILE:?}
current_offer_link=$offers_folder/current
largest_record_bytes=4194304
seconds_to_read_a_record=60

log() {
  echo "give-images-offered-by-the-image-cache: $*" >&2
}

is_digest() {
  local text=$1 hex=${1#sha256:}
  [ "$text" = "sha256:$hex" ] && [ "${#hex}" -eq 64 ] && case $hex in *[!0-9a-f]*) false ;; esac
}

docker_answers() {
  su rootless -c 'exec docker info' < /dev/null > /dev/null 2>&1
}

image_that_docker_names() {
  local reference=$1 answer
  if answer=$(
    su rootless -c 'exec docker image inspect --format "{{.Descriptor.digest}}" "$1"' sh "$reference" \
      < /dev/null 2> /dev/null
  ); then
    if is_digest "$answer"; then
      echo "$answer"
    else
      echo unknown
    fi
  elif docker_answers; then
    echo none
  else
    log "the sandbox's Docker does not answer, so the images given by the image cache stay as they are."
    return 1
  fi
}

replace_given_images_list_with_output_of() {
  if ! "$@" > "$given_images_list_file.new"; then
    rm -f "$given_images_list_file.new"
    log "could not write the list of images given by the image cache, so it stays as it is."
    return 1
  fi
  mv "$given_images_list_file.new" "$given_images_list_file"
}

given_images() {
  if [ -f "$given_images_list_file" ]; then
    cat "$given_images_list_file"
  fi
}

given_images_still_named() {
  local given_at digest reference named_image
  if [ ! -f "$given_images_list_file" ]; then
    return
  fi
  while read -r given_at digest reference; do
    named_image=$(image_that_docker_names "$reference") || return 1
    if [ "$named_image" = "$digest" ]; then
      echo "$given_at $digest $reference"
    fi
  done < "$given_images_list_file"
}

given_images_and_one_more() {
  local digest=$1 reference=$2
  given_images && echo "$(date +%s) $digest $reference"
}

given_images_but_one() {
  local digest=$1 reference=$2
  if [ -f "$given_images_list_file" ]; then
    awk -v digest="$digest" -v reference="$reference" '!($2 == digest && $3 == reference)' "$given_images_list_file"
  fi
}

drop_given_images_whose_names_moved() {
  replace_given_images_list_with_output_of given_images_still_named
}

add_given_image() {
  local digest=$1 reference=$2
  replace_given_images_list_with_output_of given_images_and_one_more "$digest" "$reference"
}

remove_given_image() {
  local digest=$1 reference=$2
  replace_given_images_list_with_output_of given_images_but_one "$digest" "$reference"
}

offer_loaded() {
  cat "$offer_loaded_file" 2> /dev/null || true
}

note_offer_loaded() {
  local offer_id=$1
  echo "$offer_id" > "$offer_loaded_file.new"
  mv "$offer_loaded_file.new" "$offer_loaded_file"
}

is_replaceable() {
  local digest=$1 reference=$2
  grep -qxF "$digest $reference" "$offer_folder/replaceable/$name_in_offers" 2> /dev/null
}

end_of_record() {
  local record_file=$1
  timeout -s KILL "$seconds_to_read_a_record" \
    su rootless -c '[ ! -f "$1" ] || exec tail -c "$2" "$1"' sh "$record_file" "$largest_record_bytes" < /dev/null
}

digests_recorded_since() {
  local since=$1 record_file records
  records=$(
    for record_file in "$pulled_images_record_file" "$made_images_record_file"; do
      end_of_record "$record_file" || exit 1
    done
  ) || return 1
  echo "$records" | awk -v since="$since" 'NF == 4 && $1 ~ /^[0-9]+$/ && $1 + 0 >= since + 0 { print $2 }' | sort -u
}

note_images_recorded_after_offer() {
  local offer_built_at
  if offer_built_at=$(cat "$offer_folder/built-at" 2> /dev/null) &&
    images_recorded_after_offer=$(digests_recorded_since "$offer_built_at"); then
    return
  fi
  images_recorded_after_offer=unknown
  log "could not read the records made after the offer $offer_id was built, so no name is moved to an offered image."
}

was_recorded_after_offer() {
  local digest=$1
  [ "$images_recorded_after_offer" = unknown ] || echo "$images_recorded_after_offer" | grep -qxF "$digest"
}

should_load() {
  local digest=$1 reference=$2 named_image=$3
  [ "$named_image" = none ] || {
    [ "$named_image" != "$digest" ] && is_replaceable "$named_image" "$reference" &&
      ! was_recorded_after_offer "$named_image"
  }
}

load_layout() {
  local layout_folder=$1
  (
    set -o pipefail
    tar --create --directory "$layout_folder" . | su rootless -c 'exec docker load --quiet' > /dev/null
  )
}

give_image() {
  local digest=$1 reference=$2 layout=$3
  add_given_image "$digest" "$reference" || return 1
  if ! load_layout "$offer_folder/layouts/$layout"; then
    remove_given_image "$digest" "$reference"
    log "could not load the image $reference ($digest) of the offer $offer_id."
    return 1
  fi
}

give_each_offered_image() {
  local digest reference layout named_image
  while read -r digest reference layout; do
    named_image=$(image_that_docker_names "$reference") || return 1
    if should_load "$digest" "$reference" "$named_image"; then
      give_image "$digest" "$reference" "$layout" < /dev/null || true
    fi
  done < "$offer_folder/images"
}

id_of_offer() {
  cat "$offer_folder/offer-id" 2> /dev/null
}

give_offered_images() {
  local offer_link_target
  if ! offer_link_target=$(readlink "$current_offer_link"); then
    return
  fi
  offer_folder=$offers_folder/$offer_link_target
  if ! offer_id=$(id_of_offer) || [ -z "$offer_id" ] || [ "$offer_id" = "$(offer_loaded)" ]; then
    return
  fi
  note_images_recorded_after_offer
  if give_each_offered_image && [ "$(id_of_offer)" = "$offer_id" ]; then
    note_offer_loaded "$offer_id"
  fi
}

drop_given_images_whose_names_moved
give_offered_images
drop_given_images_whose_names_moved
