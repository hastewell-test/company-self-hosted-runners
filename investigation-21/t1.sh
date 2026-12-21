#!/usr/bin/env bash
# investigation test 21, part T1 (the added part):
# for each candidate image of the basic sandbox: the packed and the unpacked size,
# and the time to download it and to start a container from it.
# Measured twice: in a fresh runner (Docker Engine in a container, no cache),
# and on the Docker of the job's machine itself.
set -euo pipefail
cd "$(dirname "$0")"
source ./lib.sh

M=mcr.microsoft.com/devcontainers
IMAGES=${IMAGES:-"debian:trixie-slim debian:bookworm-slim debian:trixie ubuntu:24.04 ubuntu:26.04 alpine:3.23 buildpack-deps:trixie-curl $M/base:debian $M/base:bookworm $M/base:ubuntu $M/base:noble $M/base:alpine"}
REPS=${REPS:-2}

echo "T1 started at $(date -u +%Y-%m-%dT%H:%M:%SZ), $REPS fresh runners for each image"
show_versions
create_networks
conf21
show_conf none

first=1
for img in $IMAGES; do
  key=$(image_key "$img")
  log "IMAGE $img"

  for i in $(seq 1 "$REPS"); do
    r="t1r$i"
    CUR="t1-$key-runner$i"
    start_runner "$r" none
    if [ "$first" = 1 ]; then runner_versions "$r"; first=0; fi
    steps_reset
    ok=1
    step pull docker exec "$r" docker pull "$img" || ok=0
    if [ "$ok" = 1 ]; then
      step start1 docker exec "$r" docker run --rm --entrypoint /bin/sh "$img" -c true || ok=0
      step start2 docker exec "$r" docker run --rm --entrypoint /bin/sh "$img" -c true || ok=0
      size=$(docker exec "$r" docker image inspect --format '{{.Size}}' "$img")
      shown=$(docker exec "$r" docker images --format '{{.Size}}' "$img" | head -n 1)
      layers=$(docker exec "$r" docker image inspect --format '{{len .RootFS.Layers}}' "$img")
      digest=$(docker exec "$r" docker image inspect --format '{{json .RepoDigests}}' "$img")
      packed=$(docker exec "$r" du -sm /var/lib/docker/containerd/daemon/io.containerd.content.v1.content 2>/dev/null | cut -f1 || echo "?")
      unpacked=$(docker exec "$r" du -sm /var/lib/docker/containerd/daemon/io.containerd.snapshotter.v1.overlayfs 2>/dev/null | cut -f1 || echo "?")
      packed_b=$(docker exec "$r" du -sb /var/lib/docker/containerd/daemon/io.containerd.content.v1.content 2>/dev/null | cut -f1 || echo "?")
      echo "RESULT T1 where=fresh-runner#$i image=$img ok=1 | $(steps_line) | size-field=$(awk -v s="$size" 'BEGIN { printf "%.1f", s / 1000000 }')MB shown-by-docker-images=$shown layers=$layers | store: packed=${packed}MB (${packed_b} bytes) unpacked=${unpacked}MB | digests=$digest"
    else
      echo "RESULT T1 where=fresh-runner#$i image=$img ok=0 | $(steps_line)"
    fi
    remove_runner "$r"
  done

  # On the Docker of the job's machine itself.
  CUR="t1-$key-machine"
  if docker image inspect "$img" >/dev/null 2>&1; then
    echo "the Docker of the job's machine already held $img; it is removed before the measurement"
    docker image rm -f "$img" >/dev/null 2>&1 || true
  fi
  steps_reset
  ok=1
  step pull docker pull "$img" || ok=0
  if [ "$ok" = 1 ]; then
    step start1 docker run --rm --entrypoint /bin/sh "$img" -c true || ok=0
    step start2 docker run --rm --entrypoint /bin/sh "$img" -c true || ok=0
    size=$(docker image inspect --format '{{.Size}}' "$img")
    shown=$(docker images --format '{{.Size}}' "$img" | head -n 1)
    echo "RESULT T1 where=job-machine image=$img ok=$ok | $(steps_line) | size-field=$(awk -v s="$size" 'BEGIN { printf "%.1f", s / 1000000 }')MB shown-by-docker-images=$shown"
  else
    echo "RESULT T1 where=job-machine image=$img ok=0 | $(steps_line)"
  fi
  docker image rm -f "$img" >/dev/null 2>&1 || true
done

log "T1 done"
