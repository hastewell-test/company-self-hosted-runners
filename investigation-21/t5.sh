#!/usr/bin/env bash
# investigation test 21, part T5:
# the build that the dev container CLI makes for the number of a user that is not root.
# Its time, with and without a large program (Claude Code) in the home folder of the user,
# and whether the build copies the program once more.
# The CLI runs on the job's machine and talks to the Docker of a fresh runner
# (Docker Engine in a container with an empty image store, no cache).
set -euo pipefail
cd "$(dirname "$0")"
source ./lib.sh

IMAGE=${IMAGE:-mcr.microsoft.com/devcontainers/base:ubuntu}
REPS=${REPS:-2}
CASES=${CASES:-"plain-default plain-never home-default home-never usrlocal-default"}
KEY=$(image_key "$IMAGE")
R=ru

echo "T5 started at $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "image: $IMAGE | cases: $CASES | $REPS runs for each case | version of the program: $CC_VERSION"
show_versions
echo "user of the job, who runs the CLI: $(id)"
install_cli
start_origin
conf21
show_conf none

# ---------------------------------------------------------------------------
log "preparation on the job's machine (not measured)"
timed "pull of $IMAGE by the Docker of the job's machine" docker pull -q "$IMAGE"
echo "digests of $IMAGE: $(docker image inspect --format '{{json .RepoDigests}}' "$IMAGE")"
PLATFORM=$(cc_platform_for "$IMAGE")
SUM=$(cc_checksum "$PLATFORM")
RUSER=$(docker image inspect --format '{{index .Config.Labels "devcontainer.metadata"}}' "$IMAGE" 2>/dev/null | jq -r '[.[] | .remoteUser | select(. != null)] | last // empty' 2>/dev/null || true)
if [ -z "$RUSER" ] || [ "$RUSER" = root ]; then echo "the image names no user that is not root; T5 cannot run on it"; exit 1; fi
echo "user that the label of the image names: $RUSER = $(docker run --rm --user "$RUSER" --entrypoint /bin/sh "$IMAGE" -c 'id; echo "home=$HOME"; du -sm "$HOME" 2>/dev/null' | tr '\n' ' ')"

timed "download and check of the program by the job's machine" cc_fetch_local "$PLATFORM"
timed "build and push of the image that holds only the program" make_bin_image "$PLATFORM"

# The image with the program outside the home folder, in /usr/local/bin.
ctx="$WORK_ROOT/ctx-usrlocal"; mkdir -p "$ctx"
printf 'FROM %s\nCOPY --from=%s /claude /usr/local/bin/claude\n' "$IMAGE" "localhost:$PORT_ORIGIN/inv21/claude-bin:$CC_VERSION-$PLATFORM" > "$ctx/Dockerfile"
docker build -q -t "localhost:$PORT_ORIGIN/inv21/usrlocal-$KEY:$CC_VERSION" "$ctx" >/dev/null
docker push -q "localhost:$PORT_ORIGIN/inv21/usrlocal-$KEY:$CC_VERSION" >/dev/null
echo "image with the program in /usr/local/bin, at origin: $(origin_packed "inv21/usrlocal-$KEY" "$CC_VERSION")"

# The image with the program in the home folder of the user: the install script of the makers, run as this user.
ctx="$WORK_ROOT/ctx-home"; mkdir -p "$ctx"
cat > "$ctx/Dockerfile" <<EOF
FROM $IMAGE
USER $RUSER
RUN ["bash", "-c", "export HOME=\$(getent passwd \$(id -un) | cut -d: -f6); set -o pipefail; curl -fsSL https://claude.ai/install.sh | bash -s -- $CC_VERSION; ls -la \$HOME/.local/bin; du -sm \$HOME"]
USER root
EOF
timed "build of the image with the program in the home folder" sh -c "docker build -t localhost:$PORT_ORIGIN/inv21/home-$KEY:$CC_VERSION $ctx > /tmp/inv21/build-home.log 2>&1"
tail -n 12 /tmp/inv21/build-home.log | cut -c1-300
docker push -q "localhost:$PORT_ORIGIN/inv21/home-$KEY:$CC_VERSION" >/dev/null
echo "image with the program in the home folder, at origin: $(origin_packed "inv21/home-$KEY" "$CC_VERSION")"
echo "home folder in this image: $(docker run --rm --user "$RUSER" --entrypoint /bin/sh "localhost:$PORT_ORIGIN/inv21/home-$KEY:$CC_VERSION" -c 'du -sm "$HOME"; ls -ln "$HOME/.local/bin"' | tr '\n' ' ')"

store_sizes() { # runner -> "docker=<MB> packed=<MB> unpacked=<MB>"
  echo "docker=$(docker exec "$1" du -sm /var/lib/docker 2>/dev/null | cut -f1)MB packed=$(docker exec "$1" du -sm /var/lib/docker/containerd/daemon/io.containerd.content.v1.content 2>/dev/null | cut -f1)MB unpacked=$(docker exec "$1" du -sm /var/lib/docker/containerd/daemon/io.containerd.snapshotter.v1.overlayfs 2>/dev/null | cut -f1)MB"
}

run_case() { # case repetition
  local c=$1 i=$2 img opt=() ok=1 ws cfg cid="" cimg="" before after built
  case "$c" in
    plain-*)    img=$IMAGE ;;
    home-*)     img="origin:5000/inv21/home-$KEY:$CC_VERSION" ;;
    usrlocal-*) img="origin:5000/inv21/usrlocal-$KEY:$CC_VERSION" ;;
  esac
  case "$c" in *-never) opt=(--update-remote-user-uid-default never) ;; esac
  CUR="t5-$KEY-$c-$i"
  ws="$WORK_ROOT/ws-$CUR/project"; cfg="$WORK_ROOT/def-$CUR.json"
  mkdir -p "$ws"; echo "a file of the working folder" > "$ws/file.txt"
  printf '{ "image": "%s" }\n' "$img" > "$cfg"
  log "CASE $c | run $i | image $img | option: ${opt[*]:-default}"
  start_runner "$R" none
  if [ ! -f "$OUT_DIR/runner-versions-shown" ]; then runner_versions "$R"; : > "$OUT_DIR/runner-versions-shown"; fi
  steps_reset
  step pull docker exec "$R" docker pull "$img" || ok=0
  docker exec "$R" docker images -a --no-trunc --format '{{.ID}} {{.Repository}}:{{.Tag}}' | sort > "$OUT_DIR/$CUR-images-before.txt"
  before=$(store_sizes "$R")
  load_start "$R"
  if [ "$ok" = 1 ]; then
    step up env DOCKER_HOST="$(rsock "$R")" devcontainer up --workspace-folder "$ws" --override-config "$cfg" "${opt[@]}" --log-level debug || ok=0
  fi
  load_stop "T5 image=$IMAGE case=$c run=$i (only the step 'up')"
  after=$(store_sizes "$R")
  if [ "$ok" = 1 ]; then
    cid=$(docker exec "$R" docker ps -q --filter "label=devcontainer.local_folder=$ws" | head -n 1)
    cimg=$(docker exec "$R" docker inspect --format '{{.Config.Image}}' "$cid")
    step exec env DOCKER_HOST="$(rsock "$R")" devcontainer exec --workspace-folder "$ws" --override-config "$cfg" "${opt[@]}" sh -c 'echo "inside: $(id)"; echo "inside: HOME=$HOME, owner of HOME: $(ls -dn "$HOME" | cut -d" " -f3,4)"; ls -lnL "$HOME/.local/bin/claude" /usr/local/bin/claude 2>/dev/null; for p in "$HOME/.local/bin/claude" /usr/local/bin/claude; do [ -x "$p" ] && echo "inside: $p --version = $("$p" --version 2>&1 | tail -n 1)"; done; echo "inside: owner of the working folder: $(ls -dn . | cut -d" " -f3,4)"' || ok=0
    sed 's/^/    /' "$LAST_OUT" | cut -c1-300
  fi
  docker exec "$R" docker images -a --no-trunc --format '{{.ID}} {{.Repository}}:{{.Tag}}' | sort > "$OUT_DIR/$CUR-images-after.txt"
  built=$(comm -13 "$OUT_DIR/$CUR-images-before.txt" "$OUT_DIR/$CUR-images-after.txt" | cut -d' ' -f2 | tr '\n' ' ')
  echo "RESULT T5 image=$IMAGE case=$c run=$i ok=$ok | $(steps_line) | image of the container: ${cimg:-none} | images that 'up' made: ${built:-none} | store before 'up': $before | store after 'up': $after"
  group "after $CUR"
  echo "images in the runner:"
  docker exec "$R" docker images -a --format '    {{.Repository}}:{{.Tag}} {{.ID}} {{.Size}}' || true
  if [ -n "$cimg" ]; then
    echo "the last layers of the image of the container:"
    docker exec "$R" docker history --format '    {{.Size}} | {{.CreatedBy}}' "$cimg" 2>&1 | head -n 6 | cut -c1-300 || true
  fi
  echo "steps of the dev container CLI with their times:"
  grep -E 'Start: Run: docker|Stop \([0-9]+ ms\): Run: docker|updateUID|update-uid|UID' "$OUT_DIR/${CUR}-up.txt" | cut -c1-400 | sed 's/^/    /' | tail -n 40 || true
  endgroup
  show_out "$OUT_DIR/${CUR}-up.txt" 70
  remove_runner "$R"
}

for c in $CASES; do
  for i in $(seq 1 "$REPS"); do
    run_case "$c" "$i"
  done
done

log "T5 done"
