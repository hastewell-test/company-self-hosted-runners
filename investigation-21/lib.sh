#!/usr/bin/env bash
# investigation test 21: shared setup. The first part is a copy of the setup
# of investigation test 20 (file investigation-20/lib.sh on its branch).
# The second part ("additions of test 21") is new.
#
# Source this file from a job on a Linux runner that has Docker:
#   source investigation-21/lib.sh
#
# It gives functions that start
#   - registries that run as pull through caches, one for each upstream registry,
#   - Docker Engine in a container (called "runner" here) that is pointed to them.
#
# All containers sit on two networks: NET_OUT has a path to the internet,
# NET_IN is internal. Disconnecting a container from NET_OUT cuts its path
# to every upstream registry and keeps its path to the other containers.

NET_OUT=${NET_OUT:-inv21-out}
NET_IN=${NET_IN:-inv21-in}
REGISTRY_IMAGE=${REGISTRY_IMAGE:-registry:3}
DIND_IMAGE=${DIND_IMAGE:-docker:dind}
CONF_ROOT=${CONF_ROOT:-/tmp/inv21/conf}
LOG_ROOT=${LOG_ROOT:-/tmp/inv21/logs}
# A folder of the job's machine that every runner sees at the same path.
# It must not lie under /tmp: the image of the runner puts its own /tmp over it.
WORK_ROOT=${WORK_ROOT:-$HOME/inv21/work}
# The Docker of a runner also listens at $SOCK_ROOT/<runner>/docker.sock on the job's machine.
SOCK_ROOT=${SOCK_ROOT:-/tmp/inv21/sock}
OUT_DIR=${OUT_DIR:-/tmp/inv21/out}

# Host ports of the caches (bound to 127.0.0.1 of the job's machine).
PORT_HUB=5001
PORT_MCR=5002
PORT_GHCR=5003

mkdir -p "$CONF_ROOT" "$LOG_ROOT" "$WORK_ROOT" "$SOCK_ROOT" "$OUT_DIR"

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
              -e OTEL_TRACES_EXPORTER=none -v "inv21-${name}:/var/lib/registry")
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
  rm -rf "${conf:?}"; mkdir -p "$conf/certs.d"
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
# Added in test 21: the folder $WORK_ROOT is visible in the runner at the same path, and
# the Docker of the runner has a second socket that the job's machine can use.
# Extra options for "docker create" can be given in RUNNER_EXTRA (array),
# for example a folder of the job's machine: RUNNER_EXTRA=(-v /tmp/work:/work).
start_runner() {
  local name=$1 conf="$CONF_ROOT/$2" i
  local extra=()
  if [ -n "${RUNNER_EXTRA+x}" ]; then extra=("${RUNNER_EXTRA[@]}"); fi
  mkdir -p "$SOCK_ROOT/$name"
  sudo rm -f "${SOCK_ROOT:?}/${name:?}/docker.sock"
  docker create --name "$name" --privileged --network "$NET_OUT" \
    -v "$conf/daemon.json:/etc/docker/daemon.json:ro" \
    -v "$conf/certs.d:/etc/docker/certs.d:ro" \
    -v "inv21-${name}:/var/lib/docker" \
    -v "$SOCK_ROOT/$name:/sock" \
    -v "$WORK_ROOT:$WORK_ROOT" \
    "${extra[@]}" \
    "$DIND_IMAGE" dockerd --host=unix:///var/run/docker.sock --host=unix:///sock/docker.sock >/dev/null
  docker network connect "$NET_IN" "$name"
  docker start "$name" >/dev/null
  for i in $(seq 1 90); do
    if docker exec "$name" docker info >/dev/null 2>&1; then
      sudo chmod 666 "$SOCK_ROOT/$name/docker.sock" 2>/dev/null || true
      return 0
    fi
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
  docker volume rm "inv21-$1" >/dev/null 2>&1 || true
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

# ---------------------------------------------------------------------------
# Additions of test 21
# ---------------------------------------------------------------------------

PORT_ORIGIN=5010
PORT_CORIGIN=5004
STEP_TIMEOUT=${STEP_TIMEOUT:-900}

# rsock <runner>: the value of DOCKER_HOST for the Docker of a runner.
rsock() { echo "unix://$SOCK_ROOT/$1/docker.sock"; }

# A plain registry "origin" plays a public place for images that the job makes itself.
# The job's machine pushes to localhost:5010. The runners know it as origin:5000.
start_origin() {
  create_networks
  docker inspect origin >/dev/null 2>&1 || start_registry origin "$PORT_ORIGIN"
}

# The caches of the standard setup, plus one in front of "origin".
start_caches21() {
  start_caches
  start_registry cache-origin "$PORT_CORIGIN" http://origin:5000
}

# reset_caches: every cache is removed with its storage and started again, empty.
reset_caches() {
  local c
  for c in cache-hub cache-mcr cache-ghcr cache-origin; do
    docker rm -f "$c" >/dev/null 2>&1 || true
    docker volume rm "inv21-$c" >/dev/null 2>&1 || true
  done
  start_registry cache-hub    "$PORT_HUB"     https://registry-1.docker.io
  start_registry cache-mcr    "$PORT_MCR"     https://mcr.microsoft.com
  start_registry cache-ghcr   "$PORT_GHCR"    https://ghcr.io
  start_registry cache-origin "$PORT_CORIGIN" http://origin:5000
}

# The two settings folders of test 21.
#   none: no cache. "origin" is reached directly, over plain http.
#   std:  the standard settings of test 20, and "origin" through cache-origin.
conf21() {
  conf_new none
  conf_hosts none origin:5000 http://origin:5000 http://origin:5000 '"pull", "resolve"'
  conf_standard std
  conf_hosts std origin:5000 http://origin:5000 http://cache-origin:5000 '"pull", "resolve"'
}

# --- measuring the load of a runner ----------------------------------------
# The numbers come from the control group of the container of the runner, read on
# the job's machine. They hold everything that runs inside the runner: its Docker,
# builds, and the containers that it starts. A tool that runs on the job's machine
# itself (the dev container CLI) is not inside.

cgroup_of() { # container of the job's machine -> folder of its control group
  local id pid p
  id=$(docker inspect -f '{{.Id}}' "$1")
  p="/sys/fs/cgroup/system.slice/docker-${id}.scope"
  if [ ! -d "$p" ]; then
    pid=$(docker inspect -f '{{.State.Pid}}' "$1")
    p="/sys/fs/cgroup$(awk -F: '$1=="0" {print $3}' "/proc/$pid/cgroup")"
    p=${p%/init}
  fi
  echo "$p"
}

load_sample() { # folder of a control group -> "time cpu_usec mem_current anon file wbytes rbytes"
  awk -v ts="$(date +%s.%N)" '
    FILENAME ~ /cpu\.stat$/ && $1 == "usage_usec" { cpu = $2 }
    FILENAME ~ /memory\.current$/ { mem = $1 }
    FILENAME ~ /memory\.stat$/ && $1 == "anon" { anon = $2 }
    FILENAME ~ /memory\.stat$/ && $1 == "file" { file = $2 }
    FILENAME ~ /io\.stat$/ { for (i = 2; i <= NF; i++) { split($i, kv, "="); if (kv[1] == "wbytes") w += kv[2]; if (kv[1] == "rbytes") r += kv[2] } }
    END { printf "%s %.0f %.0f %.0f %.0f %.0f %.0f\n", ts, cpu, mem, anon, file, w, r }' \
    "$1/cpu.stat" "$1/memory.current" "$1/memory.stat" "$1/io.stat" 2>/dev/null || true
}

host_written() { # bytes written to the disks of the job's machine since its start
  awk '$3 ~ /^(sd[a-z]+|nvme[0-9]+n[0-9]+|vd[a-z]+|xvd[a-z]+)$/ { s += $10 } END { printf "%.0f", s * 512 }' /proc/diskstats
}

runner_rx() { # bytes that the network interfaces of a runner received
  docker exec "$1" sh -c 'cat /sys/class/net/eth*/statistics/rx_bytes' 2>/dev/null | awk '{ s += $1 } END { printf "%.0f", s }'
}

load_start() { # runner
  LOAD_R=$1
  LOAD_CG=$(cgroup_of "$1")
  LOAD_FILE="$OUT_DIR/load-$(date +%s%N).txt"
  : > "$LOAD_FILE"
  LOAD_DISK0=$(host_written)
  LOAD_RX0=$(runner_rx "$1")
  load_sample "$LOAD_CG" >> "$LOAD_FILE"
  ( set +e; while :; do sleep 0.5; load_sample "$LOAD_CG" >> "$LOAD_FILE"; done ) &
  LOAD_PID=$!
}

load_stop() { # label
  local disk1 rx1 peak du
  kill "$LOAD_PID" 2>/dev/null || true
  wait "$LOAD_PID" 2>/dev/null || true
  load_sample "$LOAD_CG" >> "$LOAD_FILE"
  disk1=$(host_written); rx1=$(runner_rx "$LOAD_R")
  peak=$(cat "$LOAD_CG/memory.peak" 2>/dev/null || echo 0)
  du=$(docker exec "$LOAD_R" du -sm /var/lib/docker 2>/dev/null | cut -f1 || echo "?")
  awk -v label="$1" -v peak="$peak" -v d0="$LOAD_DISK0" -v d1="$disk1" -v rx0="$LOAD_RX0" -v rx1="$rx1" -v du="$du" '
    NF < 7 { next }
    !n { t0 = $1; c0 = $2; w0 = $6; r0 = $7; m0 = $3; a0 = $4 }
    { n++
      if (n > 1 && $1 > pt) { rate = ($2 - pc) / 1e6 / ($1 - pt); if (rate > maxcpu) maxcpu = rate }
      pt = $1; pc = $2
      if ($3 > maxmem) maxmem = $3; if ($4 > maxanon) maxanon = $4; if ($5 > maxfile) maxfile = $5
      t1 = $1; c1 = $2; w1 = $6; r1 = $7 }
    END {
      wall = t1 - t0; cpu = (c1 - c0) / 1e6
      printf "LOAD %s | wall %.1f s | processor %.1f s, mean %.2f cores, highest %.2f cores | memory at start %.0f MB (programs %.0f MB) | highest memory %.0f MB, of it programs %.0f MB and file pages %.0f MB | memory.peak of the control group %.0f MB | written by the runner %.0f MB, read %.0f MB | written to the disks of the machine %.0f MB | received from the network %.0f MB | folder of Docker in the runner at the end %s MB | %d samples\n",
        label, wall, cpu, (wall > 0 ? cpu / wall : 0), maxcpu, m0 / 1048576, a0 / 1048576, maxmem / 1048576, maxanon / 1048576, maxfile / 1048576, peak / 1048576,
        (w1 - w0) / 1048576, (r1 - r0) / 1048576, (d1 - d0) / 1048576, (rx1 - rx0) / 1048576, du, n }' "$LOAD_FILE"
}

# --- steps of a measured way -----------------------------------------------
# step <name> <command...>: runs the command with a time limit, keeps its output in
# a file, keeps its seconds in STEP[<name>]. Returns 1 when the command failed.
declare -A STEP
STEP_ORDER=()
CUR=${CUR:-x}
steps_reset() { STEP=(); STEP_ORDER=(); }
step() {
  local name=$1; shift
  local out="$OUT_DIR/${CUR}-${name}.txt" s rc
  s=$(now)
  set +e
  timeout "$STEP_TIMEOUT" "$@" > "$out" 2>&1
  rc=$?
  set -e
  STEP[$name]=$(elapsed "$s"); STEP_ORDER+=("$name")
  LAST_OUT=$out
  if [ "$rc" != 0 ]; then
    echo "STEP-FAILED $CUR step=$name rc=$rc after ${STEP[$name]} s; the last lines of its output:"
    tail -n 25 "$out" | cut -c1-500 | sed 's/^/    /'
    return 1
  fi
  return 0
}
steps_line() { # prints "name=seconds name=seconds ..."
  local n line=""
  for n in "${STEP_ORDER[@]}"; do line="$line $n=${STEP[$n]}"; done
  echo "${line# }"
}
steps_sum() {
  local n
  for n in "${STEP_ORDER[@]}"; do echo "${STEP[$n]}"; done | awk '{ s += $1 } END { printf "%.2f", s }'
}

# show_out <file> [lines]: the end of an output file, in a folded group of the log.
show_out() {
  group "output: $(basename "$1")"
  tail -n "${2:-60}" "$1" | cut -c1-600
  endgroup
}

# image_key <image>: a short name for an image, for labels and file names.
image_key() { echo "$1" | sed -e 's#^mcr.microsoft.com/devcontainers/##' -e 's#^origin:5000/inv21/##' | tr -c 'A-Za-z0-9.\n' '-'; }

# remote_user_of <runner> <image>: the user that the label devcontainer.metadata of a pulled image names, or nothing.
remote_user_of() {
  docker exec "$1" docker image inspect --format '{{index .Config.Labels "devcontainer.metadata"}}' "$2" 2>/dev/null \
    | jq -r '[.[] | .remoteUser | select(. != null)] | last // empty' 2>/dev/null || true
}

# install_cli: the dev container CLI on the job's machine.
DEVCONTAINER_CLI_VERSION=${DEVCONTAINER_CLI_VERSION:-0.93.0}
install_cli() {
  group "install the dev container CLI $DEVCONTAINER_CLI_VERSION on the job's machine"
  node --version; npm --version
  timed "install of the dev container CLI" sh -c "npm install -g @devcontainers/cli@$DEVCONTAINER_CLI_VERSION >/tmp/inv21/npm-cli.log 2>&1 || sudo npm install -g @devcontainers/cli@$DEVCONTAINER_CLI_VERSION >>/tmp/inv21/npm-cli.log 2>&1"
  tail -5 /tmp/inv21/npm-cli.log
  command -v devcontainer; devcontainer --version
  endgroup
}

# Claude Code: the fixed version of the tests, and its place of download.
CC_VERSION=${CC_VERSION:-2.1.345}
CC_BASE=https://downloads.claude.ai/claude-code-releases
cc_arch() { case "$(uname -m)" in x86_64) echo x64;; aarch64|arm64) echo arm64;; *) uname -m;; esac; }

# cc_manifest: downloads the release list of the fixed version once (on the job's machine).
cc_manifest() {
  local f="$WORK_ROOT/manifest-$CC_VERSION.json"
  [ -s "$f" ] || curl -fsSL -o "$f" "$CC_BASE/$CC_VERSION/manifest.json"
  echo "$f"
}
cc_checksum() { jq -r --arg p "$1" '.platforms[$p].checksum' "$(cc_manifest)"; }
cc_size() { jq -r --arg p "$1" '.platforms[$p].size' "$(cc_manifest)"; }
cc_url() { echo "$CC_BASE/$CC_VERSION/$1/claude"; }

# libc_of <image>: "musl" or "glibc", asked on the Docker of the job's machine.
libc_of() {
  if docker run --rm --entrypoint /bin/sh "$1" -c 'test -e /etc/alpine-release || (ldd --version 2>&1 | grep -qi musl)' >/dev/null 2>&1; then echo musl; else echo glibc; fi
}
cc_platform_for() { # image -> linux-x64, linux-x64-musl, ...
  local a; a=$(cc_arch)
  if [ "$(libc_of "$1")" = musl ]; then echo "linux-$a-musl"; else echo "linux-$a"; fi
}

# cc_fetch_local <platform>: the program on the job's machine, checked. Prints its path.
cc_fetch_local() {
  local p=$1 f="$WORK_ROOT/bin/$1/claude"
  if [ ! -s "$f" ]; then
    mkdir -p "$(dirname "$f")"
    curl -fsSL -o "$f" "$(cc_url "$p")"
    echo "$(cc_checksum "$p")  $f" | sha256sum -c - >/dev/null
    chmod 755 "$f"
  fi
  echo "$f"
}

# make_bin_image <platform>: an image that holds only the program, pushed to "origin".
# Prints the name that a runner uses for it.
make_bin_image() {
  local p=$1 f ctx tag
  f=$(cc_fetch_local "$p")
  ctx="$WORK_ROOT/ctx-bin-$p"; mkdir -p "$ctx"
  cp "$f" "$ctx/claude"
  printf 'FROM scratch\nCOPY --chmod=755 claude /claude\n' > "$ctx/Dockerfile"
  tag="inv21/claude-bin:$CC_VERSION-$p"
  docker build -q -t "localhost:$PORT_ORIGIN/$tag" "$ctx" >/dev/null
  docker push -q "localhost:$PORT_ORIGIN/$tag" >/dev/null
  rm -f "$ctx/claude"
  echo "origin:5000/$tag"
}

# origin_packed <repository> <tag>: packed size of an image at "origin", in MB, and the number of its layers.
origin_packed() {
  local accept='Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'
  local m d
  m=$(curl -fsSL -H "$accept" "http://127.0.0.1:$PORT_ORIGIN/v2/$1/manifests/$2")
  if echo "$m" | jq -e '.manifests' >/dev/null 2>&1; then
    d=$(echo "$m" | jq -r '[.manifests[] | select(.platform.os == "linux")][0].digest')
    m=$(curl -fsSL -H "$accept" "http://127.0.0.1:$PORT_ORIGIN/v2/$1/manifests/$d")
  fi
  echo "$m" | jq -r '[.layers[].size] | "\(add / 1000000 | floor) MB in \(length) layers, the last layer \(.[-1] / 1000000 | floor) MB"'
}
