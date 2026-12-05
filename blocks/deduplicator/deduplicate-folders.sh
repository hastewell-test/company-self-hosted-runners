#!/bin/sh
set -eu

: "${FOLDERS:?}" "${HASH_FILE:?}"

mkdir --parents "$(dirname "$HASH_FILE")"
if ! duperemove -d -A -r -q --hashfile="$HASH_FILE" $FOLDERS; then
  rm --force "$HASH_FILE"
  duperemove -d -A -r -q --hashfile="$HASH_FILE" $FOLDERS
fi
