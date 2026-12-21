#!/usr/bin/env bash
# investigation test 21, part T10:
# which tools the public, ready-made dev container images hold:
# bash, curl or wget, sha256sum, Node.js, and a few more that the ways to add a program need.
# Each image is pulled on the Docker of the job's machine, asked, and removed again.
set -euo pipefail
cd "$(dirname "$0")"
source ./lib.sh

M=mcr.microsoft.com/devcontainers
IMAGES=${IMAGES:-"$M/base:alpine $M/base:debian $M/base:ubuntu $M/cpp:latest $M/dotnet:latest $M/go:latest $M/java:latest $M/java:8 $M/javascript-node:latest $M/typescript-node:latest $M/php:latest $M/python:latest $M/ruby:latest $M/rust:latest $M/jekyll:latest $M/miniconda:latest $M/anaconda:latest $M/universal:latest"}
TOOLS="bash zsh curl wget sha256sum node npm git gpg zstd jq sudo tar unzip apt-get apk dnf"

echo "T10 started at $(date -u +%Y-%m-%dT%H:%M:%SZ)"
show_versions

# The probe runs inside the image with /bin/sh. It prints one line "PROBE key=value ...".
PROBE='
out="os=$(. /etc/os-release 2>/dev/null; echo "$ID-$VERSION_ID")"
if [ -e /etc/alpine-release ] || (ldd --version 2>&1 | grep -qi musl); then out="$out libc=musl"; else out="$out libc=glibc-$(ldd --version 2>/dev/null | head -n 1 | sed "s/.* //")"; fi
out="$out arch=$(uname -m) user=$(id -un 2>/dev/null)($(id -u)) home=$HOME"
for t in '"$TOOLS"'; do
  if p=$(command -v "$t" 2>/dev/null); then out="$out $t=$p"; else out="$out $t=-"; fi
done
if command -v node >/dev/null 2>&1; then out="$out node-version=$(node --version 2>/dev/null)"; fi
if command -v npm >/dev/null 2>&1; then out="$out npm-version=$(npm --version 2>/dev/null) npm-prefix=$(npm config get prefix 2>/dev/null)"; fi
if command -v bash >/dev/null 2>&1; then out="$out bash-version=$(bash -c "echo \$BASH_VERSION")"; fi
out="$out home-writable=$(if [ -w "$HOME" ]; then echo yes; else echo no; fi)"
echo "PROBE $out"
'

for img in $IMAGES; do
  key=$(image_key "$img")
  CUR="t10-$key"
  log "IMAGE $img"
  steps_reset
  if ! step pull docker pull "$img"; then
    echo "RESULT T10 image=$img pull=failed"
    continue
  fi
  digest=$(docker image inspect --format '{{json .RepoDigests}}' "$img")
  size=$(docker image inspect --format '{{.Size}}' "$img")
  imguser=$(docker image inspect --format '{{.Config.User}}' "$img")
  meta=$(docker image inspect --format '{{index .Config.Labels "devcontainer.metadata"}}' "$img" 2>/dev/null || true)
  ruser=$(echo "$meta" | jq -r '[.[] | .remoteUser | select(. != null)] | last // empty' 2>/dev/null || true)
  echo "pulled in ${STEP[pull]} s | size field $(awk -v s="$size" 'BEGIN { printf "%.0f MB", s / 1000000 }') | user of the image: \"${imguser}\" | user that the label names: \"${ruser}\" | digests $digest"
  echo "env of the image, PATH: $(docker image inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$img" | grep '^PATH=' | cut -c1-400)"

  # 1. as the user of the image, with a plain /bin/sh (this is what "docker exec" gives)
  r1=$(docker run --rm --entrypoint /bin/sh "$img" -c "$PROBE" 2>&1 | grep '^PROBE ' | tail -n 1 || true)
  echo "RESULT T10 image=$img as=image-user shell=sh | ${r1#PROBE }"
  # 2. as the user that the label names, with a plain /bin/sh
  if [ -n "$ruser" ]; then
    r2=$(docker run --rm --user "$ruser" --entrypoint /bin/sh "$img" -c "$PROBE" 2>&1 | grep '^PROBE ' | tail -n 1 || true)
    echo "RESULT T10 image=$img as=$ruser shell=sh | ${r2#PROBE }"
    # 3. the same user, through a login shell of bash (this reads the profile files)
    r3=$(docker run --rm --user "$ruser" --entrypoint /bin/sh "$img" -c 'command -v bash >/dev/null 2>&1 && exec bash -lc "$0" || echo "PROBE no-bash"' "$PROBE" 2>&1 | grep '^PROBE ' | tail -n 1 || true)
    echo "RESULT T10 image=$img as=$ruser shell=bash-login | ${r3#PROBE }"
  fi
  docker image rm -f "$img" >/dev/null 2>&1 || true
  docker image prune -af >/dev/null 2>&1 || true
  df -h / | tail -n 1
done

log "T10 done"
