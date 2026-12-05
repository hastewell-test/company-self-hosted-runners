#!/bin/sh
set -eu

while read -r name digest; do
  if [ -z "$name" ] || [ -z "$digest" ]; then
    continue
  fi
  if [ "$(docker image inspect --format '{{.Id}}' "$name" 2> /dev/null)" = "$digest" ]; then
    docker image rm "$name" > /dev/null
  fi
done < "${1:?}"
