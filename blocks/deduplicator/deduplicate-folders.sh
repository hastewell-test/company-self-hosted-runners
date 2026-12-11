#!/bin/sh
set -eu

hash_file=${HASH_FILE:?}

log() {
  echo "deduplicate-folders: $*" >&2
}

deduplicate() {
  duperemove -d -A -r -q --hashfile="$hash_file" "$@"
}

if [ "$#" -eq 0 ]; then
  log "no folder to deduplicate was given."
  exit 1
fi
mkdir --parents "$(dirname "$hash_file")"
if ! deduplicate "$@"; then
  rm --force "$hash_file"
  deduplicate "$@"
fi
