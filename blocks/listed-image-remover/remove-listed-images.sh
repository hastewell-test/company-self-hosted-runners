#!/bin/sh
set -eu

while read -r digest reference; do
  if [ -z "$digest" ] || [ -z "$reference" ]; then
    continue
  fi
  if [ "$(sh /blocks/sandbox/descriptor-digest-of-image.sh "$reference")" = "$digest" ]; then
    docker image rm "$reference" > /dev/null
  fi
done < "${1:?}"
