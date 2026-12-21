#!/usr/bin/env bash
# investigation test 27, part T17.
# Claude Code in each candidate image: the version and one short session with a
# call of the Bash tool. Each image is used as it comes. The log says for each
# image whether it has the certificates of the system, git and Bash.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
need_credential CLAUDE_CODE_OAUTH_TOKEN
GLIBC=$(fetch_claude linux-x64) || exit 1
MUSL=$(fetch_claude linux-x64-musl) || exit 1
chmod 777 "$WORK_ROOT"

facts() { # <box> <user>
  docker exec -u "$2" "$1" sh -c '
    . /etc/os-release 2>/dev/null; printf "os=%s | " "$PRETTY_NAME"
    printf "user=%s:%s home=%s shell-of-sh=%s | " "$(id -u)" "$(id -g)" "$HOME" "$(readlink -f /bin/sh)"
    for p in bash zsh git curl wget rg sudo node; do if command -v $p >/dev/null 2>&1; then printf "has:%s " $p; else printf "NO:%s " $p; fi; done
    if [ -s /etc/ssl/certs/ca-certificates.crt ] || [ -s /etc/ssl/cert.pem ]; then printf "has:system-certificates "; else printf "NO:system-certificates "; fi
    printf "| libstdc++: %s" "$(ls /usr/lib/libstdc++.so.6 /usr/lib/x86_64-linux-gnu/libstdc++.so.6 2>/dev/null | head -1)"
  ' 2>&1 | tr '\n' ' '
}
# try <label> <box> <user>: the version, and a session when the version came.
try() {
  local label=$1 b=$2 u=$3 s out rc
  echo "facts [$label]: $(facts "$b" "$u")"
  s=$(now); out=$(docker exec -u "$u" -w /work "$b" claude --version 2>&1); rc=$?
  echo "RESULT T17-$label version: rc=$rc seconds=$(elapsed "$s") | $(echo "$out" | tr '\n' ' ' | cut -c1-400)"
  if [ $rc -eq 0 ]; then cc "T17-$label session" "$b" "$u" -p "$PROMPT_TOOL" "${OPTS[@]}" --allowedTools Bash
  else echo "RESULT T17-$label session: not started, because the version did not come"; fi
}
# candidate <tag> <image> <program> <user>
candidate() {
  local tag=$1 image=$2 bin=$3 u=$4 b="inv27-t17-$1"
  log "T17 [$tag]: image $image, user $u, program $(basename "$(dirname "$bin")")"
  docker pull -q "$image" >/dev/null 2>&1 || { echo "RESULT T17-$tag pull FAILED"; return; }
  echo "image: $(show_image "$image") size=$(docker image inspect --format '{{.Size}}' "$image")"
  box "$b" "$image"
  docker cp "$bin" "$b:/usr/local/bin/claude" >/dev/null
  try "$tag" "$b" "$u"
}
candidate debian-slim debian:trixie-slim "$GLIBC" 0; docker rm -fv inv27-t17-debian-slim >/dev/null 2>&1
candidate ubuntu ubuntu:24.04 "$GLIBC" 0; docker rm -fv inv27-t17-ubuntu >/dev/null 2>&1
candidate buildpack-curl buildpack-deps:trixie-curl "$GLIBC" 0; docker rm -fv inv27-t17-buildpack-curl >/dev/null 2>&1
candidate devcontainer-ubuntu mcr.microsoft.com/devcontainers/base:ubuntu "$GLIBC" vscode; docker rm -fv inv27-t17-devcontainer-ubuntu >/dev/null 2>&1
candidate devcontainer-alpine mcr.microsoft.com/devcontainers/base:alpine "$MUSL" vscode; docker rm -fv inv27-t17-devcontainer-alpine >/dev/null 2>&1

# Alpine as it comes (no Bash), then with the two libraries that the makers of
# Claude Code name for Alpine, then with Bash.
candidate alpine-as-it-comes alpine:3.23 "$MUSL" 0
B=inv27-t17-alpine-as-it-comes
log "T17 [alpine]: the program for glibc in the same container (only the version)"
docker cp "$GLIBC" "$B:/usr/local/bin/claude-glibc" >/dev/null
out=$(docker exec "$B" /usr/local/bin/claude-glibc --version 2>&1); rc=$?
echo "RESULT T17-alpine program-for-glibc version: rc=$rc | $(echo "$out" | tr '\n' ' ' | cut -c1-300)"
log "T17 [alpine-plus-libraries]: after 'apk add libgcc libstdc++'"
docker exec "$B" apk add --no-cache libgcc libstdc++ 2>&1 | tail -1
try alpine-plus-libraries "$B" 0
log "T17 [alpine-plus-bash]: after 'apk add bash'"
docker exec "$B" apk add --no-cache bash 2>&1 | tail -1
try alpine-plus-bash "$B" 0
docker rm -fv "$B" >/dev/null 2>&1
echo "T17 done"
