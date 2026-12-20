#!/usr/bin/env bash
# investigation test 20, part T16:
# how long a fresh Docker Engine needs for a prebuilt dev container image,
# without a cache, with an empty cache and with a filled cache.
# The download and the unpacking are also measured apart.
set -euo pipefail
cd "$(dirname "$0")"
source ./lib.sh

IMAGES=${IMAGES:-"mcr.microsoft.com/devcontainers/base:ubuntu mcr.microsoft.com/devcontainers/python:3 mcr.microsoft.com/devcontainers/universal:latest"}
REPS=${REPS:-2}
CTR="ctr --address /run/docker/containerd/containerd.sock --namespace moby"
ACCEPT='Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'

echo "T16 started at $(date -u +%Y-%m-%dT%H:%M:%SZ), $REPS pulls for each case"
show_versions
start_caches
conf_new none
conf_standard std
show_conf none; show_conf std

# measured_pull <label> <runner> <image>
measured_pull() {
  local label=$1 r=$2 img=$3 out s rc total since
  out="$LOG_ROOT/pull-$(echo "$label" | tr -c 'A-Za-z0-9\n' '_').txt"
  since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  s=$(now)
  set +e
  docker exec "$r" docker pull "$img" 2>&1 | while IFS= read -r line; do printf '%s %s\n' "$(date +%s.%N)" "$line"; done > "$out"
  rc=${PIPESTATUS[0]}
  set -e
  total=$(elapsed "$s")
  awk -v s="$s" -v label="$label" -v total="$total" -v rc="$rc" '
    / Download complete/ { ld=$1; nd++ }
    / Pull complete/ { if (!fp) fp=$1; lp=$1; np++ }
    END { printf "MEASURE %s | rc=%s | total %.1f s | last Download-complete at %.1f s (%d lines) | first Pull-complete at %.1f s | last Pull-complete at %.1f s (%d lines)\n", label, rc, total, (ld ? ld-s : -1), nd, (fp ? fp-s : -1), (lp ? lp-s : -1), np }' "$out"
  tail -2 "$out" | cut -d' ' -f2- | cut -c1-300
  echo "  requests of the daemon during this pull, by address:"
  docker logs --since "$since" "$r" 2>&1 | grep -F 'msg="do request"' | sed -E 's/.* url="?(https?:\/\/[^\/]+)\/.*/\1/' | sort | uniq -c | sed 's/^/   /' || true
}

image_facts() { # runner image
  echo "  image in $1: $(docker exec "$1" docker image inspect --format 'Size field {{.Size}} bytes, {{len .RootFS.Layers}} layers, digests {{json .RepoDigests}}' "$2")"
  docker exec "$1" docker images --format '  docker images: {{.Repository}}:{{.Tag}} {{.Size}}' | grep -v '<none>' || true
  echo "  folders of the image store in $1 (MB):"
  docker exec "$1" sh -c 'du -sm /var/lib/docker/containerd/daemon/io.containerd.content.v1.content /var/lib/docker/containerd/daemon/io.containerd.snapshotter.v1.overlayfs /var/lib/docker 2>/dev/null' | sed 's/^/   /' || true
}

layers_of() { # base-url tag -> lines "digest size" for linux/amd64 (layers and config)
  local m d
  m=$(curl -fsSL -H "$ACCEPT" "$1/manifests/$2")
  if echo "$m" | jq -e '.manifests' >/dev/null 2>&1; then
    d=$(echo "$m" | jq -r '[.manifests[] | select(.platform.architecture=="amd64" and .platform.os=="linux")][0].digest')
    m=$(curl -fsSL -H "$ACCEPT" "$1/manifests/$d")
  fi
  echo "$m" | jq -r '(.layers[], .config) | "\(.digest) \(.size)"'
}

for img in $IMAGES; do
  ref=${img#mcr.microsoft.com/}; repo=${ref%:*}; tag=${ref##*:}
  key=$(echo "$repo" | tr '/' '-')
  log "IMAGE $img"
  echo "digest at the public place now: $(upstream_digest "$img" || echo could-not-ask)"
  layers_of "https://mcr.microsoft.com/v2/$repo" "$tag" > "/tmp/inv20/layers-$key.txt" || true
  echo "packed size for linux/amd64: $(awk '{ s += $2 } END { printf "%.0f MB in %d pieces", s/1000000, NR }' "/tmp/inv20/layers-$key.txt")"

  for i in $(seq 1 "$REPS"); do
    start_runner "d$i" none
    measured_pull "$key direct #$i" "d$i" "$img"
    [ "$i" = 1 ] && image_facts "d$i" "$img"
    remove_runner "d$i"
  done

  start_runner c0 std
  measured_pull "$key through-empty-cache" c0 "$img"
  remove_runner c0

  for i in $(seq 1 "$REPS"); do
    start_runner "w$i" std
    measured_pull "$key from-filled-cache #$i" "w$i" "$img"
    if [ "$i" = "$REPS" ]; then
      timed "$key first-container-start" docker exec "w$i" docker run --rm "$img" true
      timed "$key second-container-start" docker exec "w$i" docker run --rm "$img" true
    fi
    remove_runner "w$i"
  done

  log "$img: download and unpacking apart, with the tool ctr of the runner"
  for mode in std none; do
    r="s-$mode"
    start_runner "$r" "$mode"
    timed "$key split conf=$mode download-only(ctr content fetch)" docker exec "$r" sh -c "$CTR content fetch --hosts-dir /etc/docker/certs.d --platform linux/amd64 $img > /tmp/fetch.log 2>&1"
    [ "$TIMED_RC" = 0 ] || docker exec "$r" sh -c 'tail -5 /tmp/fetch.log' | cut -c1-300
    measured_pull "$key split conf=$mode pull-after-download" "$r" "$img"
    remove_runner "$r"
  done

  log "$img: download only, with curl on the job's machine, 3 at a time"
  timed "$key curl from-filled-cache to-/dev/null" sh -c "cut -d' ' -f1 /tmp/inv20/layers-$key.txt | xargs -P 3 -I{} curl -fsSL -o /dev/null http://127.0.0.1:$PORT_MCR/v2/$repo/blobs/{}"
  mkdir -p /tmp/inv20/dl
  timed "$key curl from-filled-cache to-disk" sh -c "cd /tmp/inv20/dl && cut -d' ' -f1 /tmp/inv20/layers-$key.txt | xargs -P 3 -I{} curl -fsSL -o {} http://127.0.0.1:$PORT_MCR/v2/$repo/blobs/{}"
  rm -rf /tmp/inv20/dl
  timed "$key curl from-public-place to-/dev/null" sh -c "cut -d' ' -f1 /tmp/inv20/layers-$key.txt | xargs -P 3 -I{} curl -fsSL -o /dev/null https://mcr.microsoft.com/v2/$repo/blobs/{}"

  echo "requests that cache-mcr got so far (count method kind status):"
  cache_requests cache-mcr
  df -h / | tail -1
done

log "sizes of the caches"
docker system df -v | sed -n '/VOLUME NAME/,/^$/p'
save_logs
group "log of cache-mcr: warnings and errors (last 15, cut)"; grep -E 'level=(warn|error)' "$LOG_ROOT/container-cache-mcr.log" | tail -15 | cut -c1-600 || true; endgroup
log "T16 done"
