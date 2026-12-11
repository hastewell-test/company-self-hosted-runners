#!/bin/sh
set -eu

: "${RECORDS_KEEPING_DAYS:?}"
record_kind=${1:?}
record_file=${2:?}
kept_lines_file=$record_file.new
keeping_days=$(echo "$RECORDS_KEEPING_DAYS" | sed 's/^0*\([0-9]\)/\1/')

log() {
  echo "keep-latest-record-lines: $*" >&2
}

fail_unless_settings_are_valid() {
  case $record_kind in
    container-creations | pulled-images | made-images) ;;
    *)
      log "the record kind is none of container-creations, pulled-images and made-images: $record_kind"
      exit 1
      ;;
  esac
  case $keeping_days in
    "" | *[!0-9]* | 0 | ????????*)
      log "the setting RECORDS_KEEPING_DAYS is not a whole number of days from 1 to 9999999: $keeping_days"
      exit 1
      ;;
  esac
}

count_of_whole_lines() {
  wc -l < "$record_file"
}

write_latest_lines_kept() {
  local whole_lines=$1 now
  now=$(date +%s)
  : > "$kept_lines_file"
  awk -F '[ ]' -v kind="$record_kind" -v whole_lines="$whole_lines" -v now="$now" \
    -v oldest_kept_time="$((now - keeping_days * 24 * 60 * 60))" -v kept_lines_file="$kept_lines_file" '
    function is_time(text) {
      return text ~ /^[0-9]+$/ && length(text) <= 12
    }
    function is_digest(text) {
      return text ~ /^sha256:[0-9a-f]+$/ && length(text) == 71
    }
    function are_layers(text,    layers, count, i) {
      if (text == "-") return 1
      count = split(text, layers, ",")
      if (count < 1 || count > 512) return 0
      for (i = 1; i <= count; i++) if (!is_digest(layers[i])) return 0
      return 1
    }
    function names_digest(reference, digest,    at) {
      at = index(reference, "@")
      return at == 0 || substr(reference, at + 1) == digest
    }
    function key_of_line() {
      if (kind == "container-creations") return $2
      if (kind == "pulled-images") return $3
      return $2 " " $3
    }
    function is_well_formed() {
      if (length($0) > 65536 || !is_time($1) || !is_digest($2)) return 0
      if (kind == "container-creations") return NF == 2
      if (kind == "pulled-images") return NF == 4 && names_digest($3, $2) && are_layers($4)
      return NF == 4 && names_digest($3, $2) && are_layers($4)
    }
    NR > whole_lines { exit }
    !is_well_formed() { next }
    {
      if ($1 + 0 > now + 0) $1 = now
      if ($1 + 0 < oldest_kept_time + 0) next
      key = key_of_line()
      if (!(key in latest) || $1 + 0 >= latest_time[key]) { latest[key] = $0; latest_time[key] = $1 + 0 }
    }
    END {
      for (key in latest) { print latest[key] > kept_lines_file; kept_line_count++ }
      print kept_line_count + 0
    }
  ' "$record_file"
}

has_every_line_kept() {
  local kept_line_count=$1
  [ "$(wc -l < "$kept_lines_file")" -eq "$kept_line_count" ]
}

replace_record_with_lines_kept() {
  local kept_line_count
  if ! kept_line_count=$(write_latest_lines_kept "$(count_of_whole_lines)") ||
    ! sort -n -o "$kept_lines_file" "$kept_lines_file" || ! has_every_line_kept "$kept_line_count"; then
    rm -f "$kept_lines_file"
    log "could not write the lines kept of $record_file, so it stays as it is."
    exit 1
  fi
  mv "$kept_lines_file" "$record_file"
}

fail_unless_settings_are_valid
if [ -f "$record_file" ]; then
  replace_record_with_lines_kept
fi
