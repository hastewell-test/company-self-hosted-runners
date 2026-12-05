#!/bin/sh
set -eu

: "${SOURCE:?}" "${DESTINATION:?}"

if [ -e "$DESTINATION" ]; then
  exit 0
fi

rm --recursive --force "$DESTINATION.new"
cp --archive --reflink=auto "$SOURCE" "$DESTINATION.new"
mv "$DESTINATION.new" "$DESTINATION"
