#!/usr/bin/env bash
# investigation test 20, part T17:
# the cache is stopped, and in other cases emptied, while a pull runs.
set -euo pipefail
cd "$(dirname "$0")"
source ./lib.sh

IMG_MCR=${IMG_MCR:-mcr.microsoft.com/devcontainers/python:3}
IMG_HUB=${IMG_HUB:-python:3}
RATE=${RATE:-80mbit}          # limit for what a cache sends, so that a pull lasts long enough
DELAY_LIMITED=${DELAY_LIMITED:-6}
DELAY_UNLIMITED=${DELAY_UNLIMITED:-0.3}
THROTTLED=0

show_versions
start_caches
conf_standard std
conf_standard stdpull '"pull"'
show_conf std; show_conf stdpull

# throttle <cache>: limits the sending rate of a cache container. It is set again after each start.
throttle() {
  local pid dev ok=1
  pid=$(docker inspect -f '{{.State.Pid}}' "$1")
  for dev in $(sudo nsenter -t "$pid" -n ip -o link | awk -F': ' '{print $2}' | sed 's/@.*//' | grep -v '^lo$'); do
    sudo nsenter -t "$pid" -n tc qdisc replace dev "$dev" root tbf rate "$RATE" burst 1mbit latency 400ms || ok=0
  done
  if [ "$ok" = 1 ]; then THROTTLED=1; echo "sending rate of $1: limited to $RATE"; else THROTTLED=0; echo "sending rate of $1: could NOT be limited"; fi
}

fill() { # image
  start_runner fill std
  timed "fill $1" docker exec fill docker pull -q "$1"
  remove_runner fill
}

requests_by_address() { # runner
  docker logs "$1" 2>&1 | grep -F 'msg="do request"' | sed -E 's/^time="([^"]+)".* url="?(https?:\/\/[^\/]+)\/.*/\2/' | sort | uniq -c | sed 's/^/   /' || true
}

# run_case <label> <conf> <image> <cache> <port> <action: stop|stop-default|restart|empty>
run_case() {
  local label=$1 conf=$2 img=$3 cache=$4 port=$5 action=$6
  local r="case" out s rc pid i t_action delay blobs_before
  log "CASE $label: conf=$conf image=$img cache=$cache action=$action"
  throttle "$cache"
  if [ "$THROTTLED" = 1 ]; then delay=$DELAY_LIMITED; else delay=$DELAY_UNLIMITED; fi
  start_runner "$r" "$conf"
  out="$LOG_ROOT/case-$(echo "$label" | tr -c 'A-Za-z0-9\n' '_').txt"
  blobs_before=$(docker logs "$cache" 2>&1 | grep -cE '"GET /v2/[^ ]+/blobs/' || true)
  s=$(now)
  ( docker exec "$r" docker pull "$img" 2>&1 | while IFS= read -r line; do printf '%s %s\n' "$(date +%s.%N)" "$line"; done > "$out"; exit "${PIPESTATUS[0]}" ) &
  pid=$!
  # wait until the cache has answered the first request for a piece of content of this pull
  for i in $(seq 1 600); do
    [ "$(docker logs "$cache" 2>&1 | grep -cE '"GET /v2/[^ ]+/blobs/' || true)" -gt "$blobs_before" ] && break
    sleep 0.1
  done
  echo "first piece of content answered by $cache at $(elapsed "$s") s after the start of the pull; waiting $delay s"
  sleep "$delay"
  t_action=$(now)
  if [ "$action" = stop ]; then
    docker stop -t 1 "$cache" >/dev/null
  elif [ "$action" = stop-default ]; then
    docker stop "$cache" >/dev/null
  elif [ "$action" = restart ]; then
    docker restart -t 1 "$cache" >/dev/null
  else
    docker exec "$cache" sh -c 'rm -rf /var/lib/registry/docker; ls -A /var/lib/registry | wc -l'
  fi
  echo "action '$action' done from $(awk -v a="$t_action" -v s="$s" 'BEGIN { printf "%.1f", a - s }') s to $(elapsed "$s") s after the start of the pull"
  set +e
  wait "$pid"; rc=$?
  set -e
  echo "RESULT $label: pull rc=$rc, total $(elapsed "$s") s"
  awk -v s="$s" -v a="$t_action" '
    / Download complete/ { if ($1 < a) db++; else da++ }
    / Pull complete/ { if ($1 < a) pb++; else pa++ }
    END { printf "  pull output: Download-complete lines before the action %d, after it %d; Pull-complete lines before %d, after %d\n", db, da, pb, pa }' "$out"
  echo "  last lines of the pull output:"; tail -4 "$out" | cut -d' ' -f2- | cut -c1-400 | sed 's/^/   /'
  echo "  requests of the daemon, by address:"; requests_by_address "$r"
  echo "  warnings and errors of the daemon (last 6, cut):"
  docker logs "$r" 2>&1 | grep -E 'level=(warning|error)' | tail -6 | cut -c1-500 | sed 's/^/   /' || true
  if docker exec "$r" docker image inspect "$img" >/dev/null 2>&1; then
    echo "  image in the runner: present, digests $(docker exec "$r" docker image inspect --format '{{json .RepoDigests}}' "$img"); at the public place now: $(upstream_digest "$img" || echo could-not-ask)"
    timed "  $label container-start" docker exec "$r" docker run --rm "$img" true
  else
    echo "  image in the runner: NOT present"
  fi
  if [ "$rc" != 0 ]; then
    echo "  the same pull again in the same runner, the cache unchanged:"
    timed "  $label second-try" docker exec "$r" docker pull -q "$img"
    echo "  requests of the daemon after the second try, by address:"; requests_by_address "$r"
  fi
  remove_runner "$r"

  if [ "$action" = stop ] || [ "$action" = stop-default ]; then
    docker start "$cache" >/dev/null; wait_registry "$port"
  elif [ "$action" = restart ]; then
    wait_registry "$port"
  else
    echo "  catalog of the emptied cache, still running: $(curl -sS "http://127.0.0.1:$port/v2/_catalog")"
    echo "  a fresh runner pulls while the emptied cache still runs:"
    start_runner after "$conf"
    local since; since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    timed "  $label fresh-pull-after-emptying" docker exec after docker pull -q "$img"
    echo "  requests of the daemon, by address:"; requests_by_address after
    echo "  requests that $cache got in this pull (count method kind status):"; cache_requests "$cache" "$since" | sed 's/^/   /'
    echo "  warnings and errors of $cache since the action (last 5, cut):"
    docker logs --since "$since" "$cache" 2>&1 | grep -E 'level=(warn|error)' | tail -5 | cut -c1-500 | sed 's/^/   /' || true
    remove_runner after
    echo "  the cache is started again, and one more fresh runner pulls:"
    docker restart -t 1 "$cache" >/dev/null; wait_registry "$port"
    start_runner after2 "$conf"
    since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    timed "  $label fresh-pull-after-restart" docker exec after2 docker pull -q "$img"
    echo "  requests that $cache got in this pull (count method kind status):"; cache_requests "$cache" "$since" | sed 's/^/   /'
    remove_runner after2
    echo "  catalog after: $(curl -sS "http://127.0.0.1:$port/v2/_catalog")"
  fi
}

log "fill the caches"
echo "digests at the public places now: $IMG_MCR $(upstream_digest "$IMG_MCR") ; $IMG_HUB $(upstream_digest "$IMG_HUB")"
fill "$IMG_MCR"
fill "$IMG_HUB"
echo "requests so far:"; for c in cache-mcr cache-hub; do echo "- $c"; cache_requests "$c"; done

run_case "A stop / hosts.toml pull+resolve"  std     "$IMG_MCR" cache-mcr $PORT_MCR stop
run_case "B stop / hosts.toml pull-only"     stdpull "$IMG_MCR" cache-mcr $PORT_MCR stop
run_case "C stop / registry-mirrors"         std     "$IMG_HUB" cache-hub $PORT_HUB stop
run_case "F stop with the default grace time / hosts.toml pull+resolve" std "$IMG_MCR" cache-mcr $PORT_MCR stop-default
run_case "G restart / hosts.toml pull+resolve" std "$IMG_MCR" cache-mcr $PORT_MCR restart
run_case "D empty / hosts.toml pull+resolve" std     "$IMG_MCR" cache-mcr $PORT_MCR empty
run_case "E empty / registry-mirrors"        std     "$IMG_HUB" cache-hub $PORT_HUB empty

save_logs
log "T17 done"
