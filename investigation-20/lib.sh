#!/usr/bin/env bash
# investigation test 20: shared setup.
#
# Source this file from a job on a Linux runner that has Docker:
#   source investigation-20/lib.sh
#
# It gives functions that start
#   - registries that run as pull through caches, one for each upstream registry,
#   - Docker Engine in a container (called "runner" here) that is pointed to them.
#
# All containers sit on two networks: NET_OUT has a path to the internet,
# NET_IN is internal. Disconnecting a container from NET_OUT cuts its path
# to every upstream registry and keeps its path to the other containers.

NET_OUT=${NET_OUT:-inv20-out}
NET_IN=${NET_IN:-inv20-in}
REGISTRY_IMAGE=${REGISTRY_IMAGE:-registry:3}
DIND_IMAGE=${DIND_IMAGE:-docker:dind}
CONF_ROOT=${CONF_ROOT:-/tmp/inv20/conf}
LOG_ROOT=${LOG_ROOT:-/tmp/inv20/logs}

# Host ports of the caches (bound to 127.0.0.1 of the job's machine).
PORT_HUB=5001
PORT_MCR=5002
PORT_GHCR=5003

mkdir -p "$CONF_ROOT" "$LOG_ROOT"

log() { printf '\n=== %s === %s\n' "$(date -u +%H:%M:%S.%3N)" "$*"; }
group() { echo "::group::$*"; }
endgroup() { echo "::endgroup::"; }
now() { date +%s.%N; }
elapsed() { awk -v s="$1" -v e="$(now)" 'BEGIN { printf "%.2f", e - s }'; }

# timed <label> <command...>: runs the command, prints "TIME <label> <seconds> rc=<code>".
# The return code of the command is kept in TIMED_RC, the seconds in TIMED_S. Never fails.
timed() {
  local label=$1; shift
  local s; s=$(now)
  set +e
  "$@"
  TIMED_RC=$?
  set -e
  TIMED_S=$(elapsed "$s")
  echo "TIME ${label} ${TIMED_S} s rc=${TIMED_RC}"
  return 0
}

show_versions() {
  group "versions of the machine of the job"
  echo "ImageOS=${ImageOS:-} ImageVersion=${ImageVersion:-} RUNNER_NAME=${RUNNER_NAME:-} RUNNER_ARCH=${RUNNER_ARCH:-}"
  uname -a
  nproc; free -m | head -2
  df -h / /mnt 2>/dev/null || df -h /
  docker version
  docker info 2>/dev/null | grep -E 'Storage Driver|driver-type|Server Version|Cgroup|Docker Root Dir' || true
  endgroup
}

create_networks() {
  docker network inspect "$NET_OUT" >/dev/null 2>&1 || docker network create "$NET_OUT" >/dev/null
  docker network inspect "$NET_IN" >/dev/null 2>&1 || docker network create --internal "$NET_IN" >/dev/null
}

wait_registry() { # hostport
  local i
  for i in $(seq 1 60); do
    curl -fsS -o /dev/null "http://127.0.0.1:$1/v2/" 2>/dev/null && return 0
    sleep 0.5
  done
  echo "registry on port $1 did not answer"; return 1
}

# start_registry <name> <hostport> [upstream url]
# With an upstream url the registry runs as a pull through cache of it.
# Without one it is a plain registry (it can play an upstream registry).
# Extra "-e" options for docker can be given in REGISTRY_EXTRA (array).
start_registry() {
  local name=$1 port=$2 remote=${3:-}
  local args=(--name "$name" --network "$NET_OUT" -p "127.0.0.1:${port}:5000"
              -e OTEL_TRACES_EXPORTER=none -v "inv20-${name}:/var/lib/registry")
  [ -n "$remote" ] && args+=(-e "REGISTRY_PROXY_REMOTEURL=${remote}")
  if [ -n "${REGISTRY_EXTRA+x}" ]; then args+=("${REGISTRY_EXTRA[@]}"); fi
  docker create "${args[@]}" "$REGISTRY_IMAGE" >/dev/null
  docker network connect "$NET_IN" "$name"
  docker start "$name" >/dev/null
  wait_registry "$port"
}

# The three caches of the standard setup.
start_caches() {
  create_networks
  start_registry cache-hub  "$PORT_HUB"  https://registry-1.docker.io
  start_registry cache-mcr  "$PORT_MCR"  https://mcr.microsoft.com
  start_registry cache-ghcr "$PORT_GHCR" https://ghcr.io
  group "versions of the caches"
  docker image inspect --format '{{.RepoTags}} {{.RepoDigests}}' "$REGISTRY_IMAGE"
  docker exec cache-hub registry --version
  endgroup
}

# conf_new <conf> [hub mirror url]
# Makes the settings folder of a runner. With a mirror url, daemon.json gets
# the documented setting "registry-mirrors" (it applies to Docker Hub only).
conf_new() {
  local conf="$CONF_ROOT/$1" mirror=${2:-}
  rm -rf "$conf"; mkdir -p "$conf/certs.d"
  if [ -n "$mirror" ]; then
    printf '{\n  "debug": true,\n  "registry-mirrors": ["%s"]\n}\n' "$mirror" > "$conf/daemon.json"
  else
    printf '{\n  "debug": true\n}\n' > "$conf/daemon.json"
  fi
}

# conf_hosts <conf> <registry host> <server url> <mirror url> <capabilities>
# Writes certs.d/<registry host>/hosts.toml, the file that Docker Engine reads
# for a registry. capabilities is for example '"pull", "resolve"' or '"pull"'.
conf_hosts() {
  local dir="$CONF_ROOT/$1/certs.d/$2"
  mkdir -p "$dir"
  cat > "$dir/hosts.toml" <<EOF
server = "$3"

[host."$4"]
  capabilities = [$5]
EOF
}

# The standard settings: Docker Hub through "registry-mirrors",
# mcr.microsoft.com and ghcr.io through hosts.toml.
# conf_standard <conf> [capabilities]
conf_standard() {
  local caps=${2:-'"pull", "resolve"'}
  conf_new "$1" "http://cache-hub:5000"
  conf_hosts "$1" mcr.microsoft.com https://mcr.microsoft.com http://cache-mcr:5000 "$caps"
  conf_hosts "$1" ghcr.io https://ghcr.io http://cache-ghcr:5000 "$caps"
}

show_conf() {
  group "settings of runner conf '$1'"
  ( cd "$CONF_ROOT/$1" && find . -type f | sort | while read -r f; do echo "--- $f"; cat "$f"; done )
  endgroup
}

# start_runner <name> <conf>: Docker Engine in a container, with a fresh, empty image store.
# Extra options for "docker create" can be given in RUNNER_EXTRA (array),
# for example a folder of the job's machine: RUNNER_EXTRA=(-v /tmp/work:/work).
start_runner() {
  local name=$1 conf="$CONF_ROOT/$2" i
  local extra=()
  if [ -n "${RUNNER_EXTRA+x}" ]; then extra=("${RUNNER_EXTRA[@]}"); fi
  docker create --name "$name" --privileged --network "$NET_OUT" \
    -v "$conf/daemon.json:/etc/docker/daemon.json:ro" \
    -v "$conf/certs.d:/etc/docker/certs.d:ro" \
    -v "inv20-${name}:/var/lib/docker" \
    "${extra[@]}" \
    "$DIND_IMAGE" dockerd --host=unix:///var/run/docker.sock >/dev/null
  docker network connect "$NET_IN" "$name"
  docker start "$name" >/dev/null
  for i in $(seq 1 90); do
    docker exec "$name" docker info >/dev/null 2>&1 && return 0
    sleep 1
  done
  echo "runner $name did not start"; docker logs "$name" 2>&1 | tail -40; return 1
}

runner_versions() { # name
  group "versions of runner '$1'"
  docker image inspect --format '{{.RepoTags}} {{.RepoDigests}}' "$DIND_IMAGE"
  docker exec "$1" docker version
  docker exec "$1" docker info | grep -E 'Storage Driver|driver-type|Server Version|Registry Mirrors|http://|Debug Mode|containerd version|Kernel' || true
  endgroup
}

# remove_runner <name>: saves its log, removes the container and its image store.
remove_runner() {
  docker logs "$1" > "$LOG_ROOT/runner-$1.log" 2>&1 || true
  docker rm -f "$1" >/dev/null 2>&1 || true
  docker volume rm "inv20-$1" >/dev/null 2>&1 || true
}

rexec() { local name=$1; shift; docker exec "$name" "$@"; }

# What a cache holds and what it was asked.
catalog() { curl -fsS "http://127.0.0.1:$1/v2/_catalog"; echo; }

# cache_requests <cache> [since]: the access log of a cache, counted by method, kind and status.
cache_requests() {
  local since=${2:-}
  docker logs ${since:+--since "$since"} "$1" 2>&1 \
    | grep -E '^[0-9a-f.:]+ - - \[.*"(GET|HEAD|PUT|POST|PATCH|DELETE) /v2/' \
    | sed -E 's/.*"(GET|HEAD|PUT|POST|PATCH|DELETE) (\/v2\/[^ ]*) HTTP[^"]*" ([0-9]{3}).*/\1 \2 \3/' \
    | awk '{ kind="other"; if ($2 ~ /\/manifests\/sha256:/) kind="manifest-by-digest"; else if ($2 ~ /\/manifests\//) kind="manifest-by-tag"; else if ($2 ~ /\/blobs\/uploads/) kind="upload"; else if ($2 ~ /\/blobs\//) kind="blob"; else if ($2 == "/v2/") kind="ping"; c[$1" "kind" "$3]++ } END { for (k in c) print c[k], k }' \
    | sort -k2
}

save_logs() {
  local c
  for c in $(docker ps -a --format '{{.Names}}'); do
    docker logs "$c" > "$LOG_ROOT/container-$c.log" 2>&1 || true
  done
}

# print_log <container> <pattern> [max lines]
print_log() {
  docker logs "$1" 2>&1 | grep -E "$2" | tail -n "${3:-40}" || true
}

# upstream_digest <image>: the digest that the public place gives for a tag now,
# asked by the Docker of the job's machine, which has no mirror.
upstream_digest() {
  docker buildx imagetools inspect "$1" --format '{{json .Manifest.Digest}}' | tr -d '"'
}
