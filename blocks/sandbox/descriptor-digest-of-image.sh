#!/bin/sh
set -eu

image=${1:?}

image_exists() {
  docker image inspect "$image" > /dev/null 2>&1
}

if digest=$(docker image inspect --format '{{.Descriptor.digest}}' "$image" 2> /dev/null); then
  case $digest in
    sha256:*)
      echo "$digest"
      exit 0
      ;;
  esac
fi
if image_exists; then
  echo "descriptor-digest-of-image: the Docker gives no descriptor digest for the image $image," \
    "so the image cannot be recognized in other Dockers." >&2
fi
exit 1
