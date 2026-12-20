#!/usr/bin/env bash
# investigation test 20, part T11:
# pulls from three public registries through pull through caches,
# then tries to push to a cache and to delete from it.
set -euo pipefail
cd "$(dirname "$0")"
source ./lib.sh

IMG_HUB=${IMG_HUB:-ubuntu:24.04}
IMG_MCR=${IMG_MCR:-mcr.microsoft.com/devcontainers/base:ubuntu}
IMG_GHCR=${IMG_GHCR:-ghcr.io/actions/actions-runner:latest}

show_versions
log "start the caches"
start_caches
for p in $PORT_HUB $PORT_MCR $PORT_GHCR; do echo "catalog on port $p at start:"; catalog "$p"; done

log "start runner r1 with the standard settings"
conf_standard std
show_conf std
start_runner r1 std
runner_versions r1

pull_and_check() { # runner image cache port
  local r=$1 img=$2 cache=$3 port=$4 since up got
  since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  log "pull $img in $r"
  timed "pull $img" rexec "$r" docker pull "$img"
  echo "pull rc=$TIMED_RC"
  up=$(upstream_digest "$img" || echo "could-not-ask")
  got=$(rexec "$r" docker image inspect --format '{{json .RepoDigests}}' "$img" 2>&1 || true)
  echo "digest at the public place now : $up"
  echo "digests of the image in $r     : $got"
  echo "requests that $cache got since the pull started (count method kind status):"
  cache_requests "$cache" "$since"
  echo "catalog of $cache:"; catalog "$port"
  echo "lines of the daemon log of $r since the pull started that name the cache: $(docker logs --since "$since" "$r" 2>&1 | grep -cF "http://$cache:5000/" || true)"
  echo "lines of the daemon log of $r since the pull started that name the public place in a request: $(docker logs --since "$since" "$r" 2>&1 | grep -F 'msg="do request"' | grep -vcF "http://$cache:5000/" || true)"
}

pull_and_check r1 "$IMG_HUB"  cache-hub  $PORT_HUB
pull_and_check r1 "$IMG_MCR"  cache-mcr  $PORT_MCR
pull_and_check r1 "$IMG_GHCR" cache-ghcr $PORT_GHCR

log "the pulled images work"
rexec r1 docker run --rm "$IMG_HUB" cat /etc/os-release | head -2
rexec r1 docker run --rm "$IMG_MCR" id vscode
rexec r1 docker images

log "a second, fresh runner r2 pulls the same images from the filled caches"
start_runner r2 std
pull_and_check r2 "$IMG_HUB"  cache-hub  $PORT_HUB
pull_and_check r2 "$IMG_MCR"  cache-mcr  $PORT_MCR
pull_and_check r2 "$IMG_GHCR" cache-ghcr $PORT_GHCR

# ---------------------------------------------------------------------------
log "try to change the caches"

tag_digest() { # port repo tag
  curl -fsSI -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json' \
    "http://127.0.0.1:$1/v2/$2/manifests/$3" | tr -d '\r' | awk 'tolower($1)=="docker-content-digest:" {print $2}'
}
req() { # method url [extra curl args...]
  local m=$1 u=$2; shift 2
  printf '%s %s -> ' "$m" "$u"
  curl -sS -o /tmp/inv20/body -w '%{http_code}' -X "$m" "$@" "$u" || true
  printf '  body: %s\n' "$(head -c 300 /tmp/inv20/body | tr -d '\n')"
}

try_change() { # port repo tag
  local port=$1 repo=$2 tag=$3 before after base="http://127.0.0.1:$1/v2/$2"
  before=$(tag_digest "$port" "$repo" "$tag")
  echo "--- cache on port $port, $repo:$tag, digest before: $before"
  req POST   "$base/blobs/uploads/"
  req PUT    "$base/manifests/$tag" -H 'Content-Type: application/vnd.oci.image.manifest.v1+json' --data '{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":"sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a","size":2},"layers":[]}'
  req PUT    "$base/manifests/inv20-new-tag" -H 'Content-Type: application/vnd.oci.image.manifest.v1+json' --data '{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":"sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a","size":2},"layers":[]}'
  req DELETE "$base/manifests/$tag"
  req DELETE "$base/manifests/$before"
  req DELETE "$base/blobs/$before"
  req POST   "http://127.0.0.1:$port/v2/inv20/new-name/blobs/uploads/"
  after=$(tag_digest "$port" "$repo" "$tag")
  echo "digest after: $after"
  if [ "$before" = "$after" ] && [ -n "$after" ]; then echo "RESULT unchanged"; else echo "RESULT CHANGED OR UNREADABLE"; fi
}

try_change $PORT_HUB  library/ubuntu 24.04
try_change $PORT_MCR  devcontainers/base ubuntu
try_change $PORT_GHCR actions/actions-runner latest

log "try 'docker push' to a cache, from the Docker of the job's machine"
docker pull -q busybox:latest
for target in "localhost:$PORT_HUB/library/ubuntu:24.04" "localhost:$PORT_HUB/inv20/new-name:1" "localhost:$PORT_MCR/devcontainers/base:ubuntu"; do
  docker tag busybox:latest "$target"
  echo "--- docker push $target"
  timed "push $target" docker push "$target"
done

log "the caches after the attempts"
for p in $PORT_HUB $PORT_MCR $PORT_GHCR; do echo "catalog on port $p:"; catalog "$p"; done
echo "tags of library/ubuntu in cache-hub (first 300 characters):"; curl -sS "http://127.0.0.1:$PORT_HUB/v2/library/ubuntu/tags/list" | head -c 300; echo
echo "tags of devcontainers/base in cache-mcr (first 300 characters):"; curl -sS "http://127.0.0.1:$PORT_MCR/v2/devcontainers/base/tags/list" | head -c 300; echo
echo "all requests that the caches got (count method kind status):"
for c in cache-hub cache-mcr cache-ghcr; do echo "- $c"; cache_requests "$c"; done

log "a third, fresh runner r3 pulls after the attempts"
start_runner r3 std
for img in "$IMG_HUB" "$IMG_MCR"; do
  timed "pull $img" rexec r3 docker pull -q "$img"
  echo "upstream now: $(upstream_digest "$img")"
  echo "in r3       : $(rexec r3 docker image inspect --format '{{json .RepoDigests}}' "$img")"
done

log "sizes"
docker system df -v | sed -n '/VOLUME NAME/,/^$/p'
df -h / | tail -1

save_logs
for c in cache-hub cache-mcr cache-ghcr; do
  group "log of $c: warnings and errors (last 4, cut)"; grep -E 'level=(warn|error)' "$LOG_ROOT/container-$c.log" | tail -4 | cut -c1-300 || true; endgroup
done
group "daemon log of r1: the addresses that it sent requests to (count, address)"
grep -F 'msg="do request"' "$LOG_ROOT/container-r1.log" | sed -E 's/.* url="?(https?:\/\/[^\/]+)\/.*/\1/' | sort | uniq -c || true
endgroup
group "daemon log of r1: the requests that did not go to a cache (method, address, cut)"
grep -F 'msg="do request"' "$LOG_ROOT/container-r1.log" | grep -vF 'url="http://cache-' | sed -E 's/.*request.method=([A-Z]+).* url="?([^" ]+).*/\1 \2/' | sed -E 's/(sha256:[0-9a-f]{12})[0-9a-f]+/\1/' | cut -c1-200 || true
endgroup
log "T11 done"
