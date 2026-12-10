#!/bin/sh
set -eu

: "${UNUSED_DAYS:?}" "${MAX_SIZE:?}"
record_file=${1:?}
last_uses_file=${2:?}
kept_images_file=${3:-}
unused_days=$(echo "$UNUSED_DAYS" | sed 's/^0*\([0-9]\)/\1/')
max_size=$MAX_SIZE
longest_hours_docker_accepts=2562047
now=$(date +%s)
work_folder=$(mktemp -d)
trap 'rm -rf "$work_folder"' EXIT

log() {
  echo "remove-unused-images-and-build-cache: $1" >&2
}

bytes_of_max_size() {
  echo "$max_size" | awk '/^[0-9]{1,15}[KMGTkmgt]?$/ {
    unit = toupper(substr($0, length($0)))
    if (unit !~ /[KMGT]/) unit = ""
    bytes = substr($0, 1, length($0) - length(unit)) * 2 ^ (unit == "" ? 0 : index("KMGT", unit) * 10)
    if (bytes < 2 ^ 62) printf "%.0f\n", bytes
  }'
}

fail_unless_settings_are_valid() {
  case $unused_days in
    "" | *[!0-9]* | 0 | ????????*)
      log "the setting UNUSED_DAYS is not a whole number of days from 1 to 9999999: $unused_days"
      exit 1
      ;;
  esac
  if [ -z "$(bytes_of_max_size)" ]; then
    log "the setting MAX_SIZE is not a size such as 20G, or it is too large: $max_size"
    exit 1
  fi
}

bytes_of_images() {
  docker system df --format '{{.Type}} {{.Size}}' | awk '$1 == "Images" && match($2, /^[0-9.]+/) {
    number = substr($2, 1, RLENGTH)
    unit = substr($2, RLENGTH + 1)
    power = (unit == "B") ? 0 : (unit == "kB") ? 1 : (unit == "MB") ? 2 : (unit == "GB") ? 3 : (unit == "TB") ? 4 : -1
    if (power >= 0) printf "%.0f\n", number * 1000 ^ power
  }'
}

images_fit_max_size() {
  local images_bytes
  images_bytes=$(bytes_of_images)
  if [ -z "$images_bytes" ]; then
    log "could not read the size of the images from Docker, so no more images are removed"
    exit 1
  fi
  [ "$images_bytes" -le "$max_bytes" ]
}

write_digest_id_and_layers_of_image() {
  local image_id=$1 digest layers
  digest=$(descriptor-digest-of-image "$image_id") || return 1
  layers=$(docker image inspect --format '{{join .RootFS.Layers ","}}' "$image_id" 2> /dev/null) || layers=""
  echo "$digest $image_id $layers"
}

write_images_and_their_names() {
  local image_id
  docker image ls --all --no-trunc --format '{{.ID}} {{.Repository}}:{{.Tag}}' > "$work_folder/image-ids-and-names"
  for image_id in $(cut -d " " -f 1 "$work_folder/image-ids-and-names" | sort -u); do
    write_digest_id_and_layers_of_image "$image_id" || true
  done > "$work_folder/digests-ids-and-layers"
  awk '
    FILENAME == ARGV[1] { digest_of_id[$2] = $1; next }
    $1 in digest_of_id { print digest_of_id[$1], $2 }
  ' "$work_folder/digests-ids-and-layers" "$work_folder/image-ids-and-names" > "$work_folder/image-references"
}

take_record() {
  if [ -f "$record_file" ]; then
    mv "$record_file" "$record_file.taken-$now"
  fi
}

taken_records() {
  ls "$record_file".taken-* 2> /dev/null || true
}

update_last_uses() {
  write_images_and_their_names
  touch "$last_uses_file"
  taken_records | xargs cat > "$work_folder/taken-record"
  awk -v now="$now" '
    FILENAME == ARGV[1] { if (!($1 in used) || $2 > used[$1]) used[$1] = $2; next }
    FILENAME == ARGV[2] { if ($1 <= now && (!($2 in used) || $1 > used[$2])) used[$2] = $1; next }
    { present[$1] = 1 }
    END {
      for (image in present) print image, (image in used ? used[image] : now)
    }
  ' "$last_uses_file" "$work_folder/taken-record" "$work_folder/image-references" > "$last_uses_file.new"
  mv "$last_uses_file.new" "$last_uses_file"
  taken_records | xargs rm -f
}

write_kept_image_digests() {
  if [ -n "$kept_images_file" ] && [ ! -f "$kept_images_file" ]; then
    log "the list of kept images $kept_images_file is missing, so no image is removed"
    exit 1
  fi
  if [ -n "$kept_images_file" ]; then
    awk '
      FILENAME == ARGV[1] { kept[$1] = 1; kept[$2] = 1; next }
      $1 in kept || $2 in kept { print $1 }
    ' "$kept_images_file" "$work_folder/image-references" | sort -u > "$work_folder/kept-image-digests"
  else
    : > "$work_folder/kept-image-digests"
  fi
}

write_last_uses_counting_built_images() {
  awk '
    FILENAME == ARGV[1] { used[$1] = $2; next }
    FILENAME == ARGV[2] { kept[$1] = 1; next }
    { layers[$1] = $3 }
    END {
      for (base in used) {
        last_use = used[base]
        for (built in layers) {
          if (built != base && !(built in kept) && (built in used) && layers[base] != "" &&
              index(layers[built], layers[base] ",") == 1 && used[built] > last_use) {
            last_use = used[built]
          }
        }
        print base, last_use
      }
    }
  ' "$last_uses_file" "$work_folder/kept-image-digests" "$work_folder/digests-ids-and-layers" |
    sort -k 2,2n > "$work_folder/last-uses-counting-built-images"
}

names_of_image() {
  local image=$1
  awk -v image="$image" '$1 == image && $2 !~ /:<none>$/ { print $2 }' "$work_folder/image-references"
}

id_of_image() {
  local image=$1
  awk -v image="$image" '$1 == image { print $2; exit }' "$work_folder/digests-ids-and-layers"
}

is_kept() {
  local image=$1
  grep -qxF "$image" "$work_folder/kept-image-digests"
}

is_present() {
  local image=$1
  docker image inspect "$(id_of_image "$image")" > /dev/null 2>&1
}

remove_image() {
  local image=$1 names name
  names=$(names_of_image "$image")
  if [ -z "$names" ]; then
    docker image rm "$(id_of_image "$image")" > /dev/null 2>&1 || true
  fi
  for name in $names; do
    if [ "$(descriptor-digest-of-image "$name")" = "$image" ]; then
      docker image rm "$name" > /dev/null 2>&1 || true
    fi
  done
  ! is_present "$image"
}

described_image() {
  local image=$1 names
  names=$(names_of_image "$image" | tr "\n" " ")
  echo "$names$image"
}

remove_images_unused_too_long() {
  local oldest_kept_use=$((now - unused_days * 24 * 60 * 60)) image last_use description
  while read -r image last_use; do
    description=$(described_image "$image")
    if [ "$last_use" -lt "$oldest_kept_use" ] && ! is_kept "$image" && remove_image "$image"; then
      log "removed the image $description, because no job used it for more than $unused_days days"
    fi
  done < "$work_folder/last-uses-counting-built-images"
}

remove_build_cache_unused_too_long() {
  local hours=$((unused_days * 24)) freed
  if [ "$hours" -gt "$longest_hours_docker_accepts" ]; then
    return
  fi
  if ! docker builder prune --force --all --filter "until=${hours}h" > "$work_folder/build-cache-removal"; then
    log "could not remove the build cache that no job used for more than $unused_days days"
    return
  fi
  freed=$(awk -F '\t' '$1 == "Total:" { print $2 }' "$work_folder/build-cache-removal")
  if [ -n "$freed" ] && [ "$freed" != 0B ]; then
    log "removed $freed of build cache, because no job used it for more than $unused_days days"
  fi
}

remove_least_recently_used_beyond_max_size() {
  local image last_use description
  while read -r image last_use; do
    if images_fit_max_size; then
      return
    fi
    description=$(described_image "$image")
    if is_present "$image" && ! is_kept "$image" && remove_image "$image"; then
      log "removed the least recently used image $description to keep the images within the setting MAX_SIZE"
    fi
  done < "$work_folder/last-uses-counting-built-images"
  if ! images_fit_max_size; then
    log "the images stay above the setting MAX_SIZE, because the other images are kept or in use"
  fi
}

take_record
update_last_uses
fail_unless_settings_are_valid
max_bytes=$(bytes_of_max_size)
write_kept_image_digests
write_last_uses_counting_built_images
remove_images_unused_too_long
remove_build_cache_unused_too_long
remove_least_recently_used_beyond_max_size
update_last_uses
