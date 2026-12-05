#!/bin/sh
set -eu

folder=${1:?}
owner=${2:?}
docker_process_id=$(cat "/run/user/$(id -u rootless)/docker.pid")

in_namespaces_of_docker() {
  nsenter --user --mount --target "$docker_process_id" "$@"
}

if ! expr "$owner" : '[0-9][0-9]*:[0-9][0-9]*$' > /dev/null; then
  echo "The owner is not a user ID and a group ID such as 1000:1000: $owner" >&2
  exit 1
fi

mkdir --parents "$folder"
chown rootless:rootless "$folder"
in_namespaces_of_docker chown "$owner" "$folder"
umask 022
in_namespaces_of_docker --setuid "${owner%:*}" --setgid "${owner#*:}" \
  tar --extract --no-same-owner --no-same-permissions --directory "$folder"
