#!/bin/sh
set -eu

if [ -s /tmp/project-only-image-ids ]; then
  xargs docker image rm < /tmp/project-only-image-ids > /dev/null
fi

if [ -f /tmp/image-names-before-project-only ]; then
  while read -r name image_id; do
    if ! docker image inspect "$name" > /dev/null 2>&1; then
      docker tag "$image_id" "$name"
    fi
  done < /tmp/image-names-before-project-only
fi
