#!/bin/bash
# The first program of the container of a runner. It runs as root and keeps
# the Docker of the runner running. When that Docker ends, a job goes on, and
# the Docker starts again.
#
# The Docker is the one of the machine around the runner, handed in read-only
# at /opt/machine. Its networks lie in the range that the machine keeps free
# for a Docker inside one of its containers.
set -uo pipefail

chown runner:runner /home/runner/_work
export PATH=/opt/machine/bin:/opt/machine/shim
while true; do
  dockerd \
    --group docker \
    --pidfile /run/machine/docker.pid \
    --exec-root /run/machine/docker \
    --cgroup-parent "$(</run/machine-cgroup-parent)" \
    --bip 100.96.1.1/24 \
    --default-address-pool base=100.96.16.0/20,size=24
  /bin/sleep 1
done
