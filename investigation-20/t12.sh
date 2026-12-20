#!/usr/bin/env bash
# investigation test 20, part T12:
# a tag is moved at its upstream registry, and the path to the upstream registry is cut.
# Part 1 uses a local registry ("origin") that plays the upstream registry.
# Part 2 cuts the path to two real upstream registries.
set -euo pipefail
cd "$(dirname "$0")"
source ./lib.sh

PORT_ORIGIN=5010
PORT_CA=5011
PORT_CB=5012
PORT_CH=5013
PORT_CR=5014
IMG_HUB=${IMG_HUB:-ubuntu:24.04}
IMG_MCR=${IMG_MCR:-mcr.microsoft.com/devcontainers/base:ubuntu}
PULL_TIMEOUT=${PULL_TIMEOUT:-240}

show_versions
create_networks

log "PART 1: a played upstream registry"
start_registry origin        $PORT_ORIGIN
start_registry cache-a       $PORT_CA http://origin:5000
start_registry cache-b       $PORT_CB http://origin:5000
start_registry cache-fakehub $PORT_CH http://origin:5000
start_registry cache-ar      $PORT_CR http://origin:5000
docker image inspect --format '{{.RepoTags}} {{.RepoDigests}}' "$REGISTRY_IMAGE"
docker exec origin registry --version

# conf b: hosts.toml, the cache has only the right "pull"
conf_new b
conf_hosts b origin:5000 http://origin:5000 http://cache-b:5000 '"pull"'
# conf a: hosts.toml, the cache has the rights "pull" and "resolve"
conf_new a
conf_hosts a origin:5000 http://origin:5000 http://cache-a:5000 '"pull", "resolve"'
# conf ar: hosts.toml, the cache has the rights "pull", "resolve" and "referrers"
conf_new ar
conf_hosts ar origin:5000 http://origin:5000 http://cache-ar:5000 '"pull", "resolve", "referrers"'
# conf hub: the documented setting "registry-mirrors"; origin plays Docker Hub behind the cache
conf_new hub http://cache-fakehub:5000
show_conf b; show_conf a; show_conf ar; show_conf hub

declare -A IMG=( [b]=origin:5000/inv20/moving:stable [a]=origin:5000/inv20/moving:stable [ar]=origin:5000/inv20/moving:stable [hub]=inv20-moving-hub:stable )
CONFS="b a ar hub"

docker pull -q busybox:latest
for n in 1 2 3 4 5; do
  printf 'FROM busybox:latest\nRUN echo content-%s > /content\n' "$n" | docker build -q -t "inv20-content:$n" - >/dev/null
done

origin_digest() { # repo
  curl -fsSI -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json' \
    "http://127.0.0.1:$PORT_ORIGIN/v2/$1/manifests/stable" | tr -d '\r' | awk 'tolower($1)=="docker-content-digest:" {print $2}'
}

move_tag() { # n
  local repo
  for repo in inv20/moving library/inv20-moving-hub; do
    docker tag "inv20-content:$1" "localhost:$PORT_ORIGIN/$repo:stable"
    docker push -q "localhost:$PORT_ORIGIN/$repo:stable" >/dev/null
  done
  log "origin: the tag 'stable' now means content-$1 (digest $(origin_digest inv20/moving))"
}

show_ips() {
  group "addresses of the containers"
  docker ps --format '{{.Names}}' | while read -r c; do
    echo "$c $(docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}}={{$v.IPAddress}} {{end}}' "$c")"
  done
  endgroup
}

origin_requests() { # since
  echo "requests that origin got (address, method, path, status):"
  docker logs --since "$1" origin 2>&1 \
    | grep -E '"(GET|HEAD) /v2/[^ ]+' \
    | sed -E 's/^([0-9.]+) .*"(GET|HEAD) (\/v2\/[^ ]*) HTTP[^"]*" ([0-9]{3}).*/  \1 \2 \3 \4/' | sed -E 's/(sha256:[0-9a-f]{12})[0-9a-f]+/\1/' || true
}

# try_pull <label> <runner> <image> [content]
try_pull() {
  local label=$1 r=$2 img=$3 since
  since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  echo
  echo "--- $label: docker pull $img in $r"
  timed "$label" timeout "$PULL_TIMEOUT" docker exec "$r" docker pull "$img"
  if [ "$TIMED_RC" = 0 ]; then
    local content=""
    if [ "${4:-}" = content ]; then content="content=$(docker exec "$r" docker run --rm "$img" cat /content 2>&1 | tail -1) "; fi
    echo "RESULT $label: pull OK in $TIMED_S s ${content}digests=$(docker exec "$r" docker image inspect --format '{{json .RepoDigests}}' "$img" 2>&1)"
  else
    echo "RESULT $label: pull FAILED rc=$TIMED_RC after $TIMED_S s"
  fi
  if docker ps --format '{{.Names}}' | grep -qx origin; then origin_requests "$since"; fi
}

round() { # label-prefix runner-prefix (fresh runners)   or   label-prefix "same"
  local c r
  for c in $CONFS; do
    if [ "$2" = same ]; then r="p-$c"; else r="$2-$c"; start_runner "$r" "$c"; fi
    try_pull "$1/$c" "$r" "${IMG[$c]}" content
    if [ "$2" != same ]; then remove_runner "$r"; fi
  done
}

move_tag 1
for c in $CONFS; do start_runner "p-$c" "$c"; done
runner_versions p-b
show_ips

log "1. first pull, in a runner that is kept (p-<conf>)"
round "1-first-pull" same

log "2. the tag is moved at origin to content-2; origin answers"
move_tag 2
round "2-moved/same-runner" same
round "2-moved/fresh-runner" f2

log "3. the tag is moved to content-3, and origin is stopped before anyone asks"
move_tag 3
docker stop origin >/dev/null
round "3-origin-stopped/fresh-runner" f3
round "3-origin-stopped/same-runner" same

log "4. origin is started again"
docker start origin >/dev/null; wait_registry $PORT_ORIGIN
round "4-origin-back/fresh-runner" f4

log "5. the tag is moved to content-4, and origin is paused: it accepts no data and answers nothing"
move_tag 4
docker pause origin >/dev/null
round "5-origin-silent/fresh-runner" f5
docker unpause origin >/dev/null

log "6. origin answers again"
round "6-origin-back/fresh-runner" f6

echo "requests that the caches of part 1 got (count method kind status):"
for c in cache-a cache-b cache-ar cache-fakehub; do echo "- $c"; cache_requests "$c"; done
save_logs
group "log of cache-a, warnings and errors (last 40)"; grep -E 'level=(warn|error)' "$LOG_ROOT/container-cache-a.log" | tail -40 || true; endgroup
group "log of cache-fakehub, warnings and errors (last 40)"; grep -E 'level=(warn|error)' "$LOG_ROOT/container-cache-fakehub.log" | tail -40 || true; endgroup
for c in $CONFS; do remove_runner "p-$c"; done
docker rm -f origin cache-a cache-b cache-ar cache-fakehub >/dev/null

# ---------------------------------------------------------------------------
log "PART 2: the path to two real upstream registries is cut"
start_caches
conf_standard std
conf_standard stdpull '"pull"'
conf_standard stdref '"pull", "resolve", "referrers"'
show_conf std; show_conf stdpull; show_conf stdref

start_runner w1 std
try_pull "fill/$IMG_HUB" w1 "$IMG_HUB"
try_pull "fill/$IMG_MCR" w1 "$IMG_MCR"
remove_runner w1

start_runner c-std std
start_runner c-pull stdpull
start_runner c-ref stdref
log "cut: the caches and the two fresh runners lose the network that has a path to the internet"
for c in cache-hub cache-mcr cache-ghcr c-std c-pull c-ref; do docker network disconnect "$NET_OUT" "$c"; done
echo "check from c-std: $(docker exec c-std sh -c 'wget -q -T 5 -O /dev/null https://mcr.microsoft.com/v2/ 2>&1; echo "wget rc=$?"' | tail -1)"
echo "check from cache-mcr: $(docker exec cache-mcr sh -c 'wget -q -T 5 -O /dev/null https://mcr.microsoft.com/v2/ 2>&1; echo "wget rc=$?"' | tail -1)"

try_pull "cut/registry-mirrors/$IMG_HUB" c-std "$IMG_HUB"
try_pull "cut/hosts.toml-pull+resolve/$IMG_MCR" c-std "$IMG_MCR"
try_pull "cut/hosts.toml-pull-only/$IMG_MCR" c-pull "$IMG_MCR"
try_pull "cut/hosts.toml-pull+resolve+referrers/$IMG_MCR" c-ref "$IMG_MCR"
echo "requests of the daemon of c-ref, by address:"
docker logs c-ref 2>&1 | grep -F 'msg="do request"' | sed -E 's/.* url="?(https?:\/\/[^\/]+)\/.*/\1/' | sort | uniq -c || true
try_pull "cut/registry-mirrors(second runner)/$IMG_HUB" c-pull "$IMG_HUB"

log "the path is opened again"
for c in cache-hub cache-mcr cache-ghcr c-std c-pull c-ref; do docker network connect "$NET_OUT" "$c"; done
sleep 2
try_pull "open-again/hosts.toml-pull-only/$IMG_MCR" c-pull "$IMG_MCR"
echo "digest at the public place now: $IMG_HUB $(upstream_digest "$IMG_HUB")"
echo "digest at the public place now: $IMG_MCR $(upstream_digest "$IMG_MCR")"

echo "requests that the caches of part 2 got (count method kind status):"
for c in cache-hub cache-mcr; do echo "- $c"; cache_requests "$c"; done
save_logs
group "log of cache-mcr, warnings and errors (last 40)"; grep -E 'level=(warn|error)' "$LOG_ROOT/container-cache-mcr.log" | tail -40 || true; endgroup
group "log of cache-hub, warnings and errors (last 40)"; grep -E 'level=(warn|error)' "$LOG_ROOT/container-cache-hub.log" | tail -40 || true; endgroup
log "T12 done"
