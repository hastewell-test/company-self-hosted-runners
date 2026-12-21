#!/usr/bin/env bash
# investigation test 21, part T13:
# the dev container CLI starts an image that is not a dev container.
# For each candidate image: a definition of one line outside the working folder,
# "devcontainer up" with --override-config, then one command inside.
# Everything runs on the Docker of the job's machine itself.
set -euo pipefail
cd "$(dirname "$0")"
source ./lib.sh

IMAGES=${IMAGES:-"debian:trixie-slim debian:bookworm-slim debian:trixie ubuntu:24.04 ubuntu:26.04 alpine:3.23 buildpack-deps:trixie-curl mcr.microsoft.com/devcontainers/base:debian mcr.microsoft.com/devcontainers/base:ubuntu mcr.microsoft.com/devcontainers/base:alpine"}
T13_ROOT=/tmp/inv21/t13

echo "T13 started at $(date -u +%Y-%m-%dT%H:%M:%SZ)"
show_versions
echo "user of the job: $(id)"
install_cli

images_list() { docker images -a --no-trunc --format '{{.ID}} {{.Repository}}:{{.Tag}}' | sort; }

for img in $IMAGES; do
  key=$(image_key "$img")
  CUR="t13-$key"
  ws="$T13_ROOT/ws-$key/project"
  cfgdir="$T13_ROOT/definitions"
  cfg="$cfgdir/definition-$key.json"
  mkdir -p "$ws" "$cfgdir"
  echo "a file of the working folder" > "$ws/file-of-the-working-folder.txt"
  printf '{ "image": "%s" }\n' "$img" > "$cfg"
  log "IMAGE $img"
  echo "definition $cfg: $(cat "$cfg")"
  echo "working folder $ws: $(ls -A "$ws" | tr '\n' ' ')"

  steps_reset
  ok=1
  step pull docker pull "$img" || ok=0
  images_list > "$OUT_DIR/$CUR-images-before.txt"
  echo "image as pulled: $(docker image inspect --format 'user="{{.Config.User}}" entrypoint={{json .Config.Entrypoint}} cmd={{json .Config.Cmd}} label-devcontainer.metadata={{if index .Config.Labels "devcontainer.metadata"}}present{{else}}absent{{end}} digests={{json .RepoDigests}}' "$img" 2>&1)"

  if [ "$ok" = 1 ]; then
    step up devcontainer up --workspace-folder "$ws" --override-config "$cfg" || ok=0
    up_out=$LAST_OUT
    echo "last line of the output of 'devcontainer up': $(tail -n 1 "$up_out" | cut -c1-600)"
    show_out "$up_out" 80
  fi
  cid=""
  if [ "$ok" = 1 ]; then
    cid=$(tail -n 1 "$up_out" | jq -r '.containerId // empty' 2>/dev/null || true)
    step exec devcontainer exec --workspace-folder "$ws" --override-config "$cfg" echo ok || ok=0
    echo "output of 'devcontainer exec ... echo ok': $(tail -n 3 "$LAST_OUT" | tr '\n' '|' | cut -c1-300)"
    step exec2 devcontainer exec --workspace-folder "$ws" --override-config "$cfg" sh -c 'echo "inside: id=$(id)"; echo "inside: the current folder is $(pwd)"; echo "inside: HOME=$HOME"; echo "inside: files=$(ls -A | tr "\n" " ")"; head -n 2 /etc/os-release' || ok=0
    sed 's/^/    /' "$LAST_OUT" | cut -c1-300
  fi

  images_list > "$OUT_DIR/$CUR-images-after.txt"
  new_images=$(comm -13 "$OUT_DIR/$CUR-images-before.txt" "$OUT_DIR/$CUR-images-after.txt" | tr '\n' ';')
  echo "images that exist after 'up' and did not exist before: ${new_images:-none}"

  if [ -n "$cid" ]; then
    echo "container $cid:"
    docker inspect "$cid" --format '    image of the container: {{.Config.Image}}
    user of the container: "{{.Config.User}}"
    entrypoint: {{json .Config.Entrypoint}}
    command: {{json .Config.Cmd}}
    mounts: {{range .Mounts}}{{.Type}} {{.Source}} -> {{.Destination}}; {{end}}
    labels: {{range $k, $v := .Config.Labels}}{{$k}}={{$v}} | {{end}}' | cut -c1-1500
    if docker inspect "$cid" --format '{{index .Config.Labels "devcontainer.metadata"}}' | grep -q .; then meta=present; else meta=absent; fi
    echo "    label devcontainer.metadata on the container: $meta"
    docker rm -f "$cid" >/dev/null
  else
    meta=unknown
  fi
  echo "RESULT T13 image=$img ok=$ok | $(steps_line) | new-images=${new_images:-none} | metadata-label-on-container=$meta"
done

log "T13 done"
docker images --format '{{.Repository}}:{{.Tag}} {{.Size}}' | sort
