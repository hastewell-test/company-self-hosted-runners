#!/bin/sh
set -eu

while read -r name digest; do
  if [ -z "$name" ] || [ -z "$digest" ]; then
    continue
  fi
  if [ "$(sh /blocks/sandbox/descriptor-digest-of-image.sh "$name")" = "$digest" ]; then
    docker image rm "$name" > /dev/null
  fi
done < "${1:?}"
