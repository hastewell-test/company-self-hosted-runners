#!/bin/sh
set -eu

if [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2> /dev/null)" = 1 ]; then
  echo "sandbox: the kernel keeps ordinary users from making user namespaces, which the sandbox's Docker needs." \
    "The limit is lifted on the machine with: sudo sysctl --write kernel.apparmor_restrict_unprivileged_userns=0" >&2
  exit 1
fi

rootless_user_id=$(id -u rootless)

echo "rootless:100000:$SUBUID_AND_SUBGID_COUNT" > /etc/subuid
echo "rootless:100000:$SUBUID_AND_SUBGID_COUNT" > /etc/subgid

sh "$(dirname "$0")/prevent-connections-to-local-network.sh" "$rootless_user_id"

ln -sf "/run/user/$rootless_user_id/docker.sock" /run/docker.sock

for command in extract-into-folder record-container-creations record-image-pulls remove-all-but-images \
  remove-unused-images-and-build-cache; do
  install --mode 755 "$(dirname "$0")/$command.sh" "/usr/local/bin/$command"
done

if [ "${DOCKER_DATA_OUTLIVES_SANDBOX:-no}" = yes ]; then
  exec 9> /home/rootless/.local/share/docker/sandbox-lock
  if ! flock --nonblock 9; then
    echo "sandbox: the Docker data is in use by another sandbox, so the sandbox stops." >&2
    exit 75
  fi
fi

export TINI_SUBREAPER=1
exec su rootless -c "exec dockerd-entrypoint.sh dockerd"
