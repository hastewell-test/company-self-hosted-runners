#!/usr/bin/env bash
# investigation test 21, parts T2 and T3:
# each way to add one large program (Claude Code, a fixed version) to a container
# of a public image, measured until "claude --version" answers inside.
# Each way runs in a fresh runner (Docker Engine in a container with an empty
# image store), three times: without a cache, with an empty cache, with a filled cache.
# For each run, the load of the runner is read from its control group (T3).
# No session of the program is started, and no credential is used.
set -euo pipefail
cd "$(dirname "$0")"
source ./lib.sh

IMAGE=${IMAGE:?the image of the dev container}
WAYS=${WAYS:-"base A1root A1user A2 A3 A4 A5cp A5mount A6 B1 B1node B2 B3run B3copy C1"}
PASSES=${PASSES:-"none empty filled"}
FEATURE_OFFICIAL=${FEATURE_OFFICIAL:-ghcr.io/anthropics/devcontainer-features/claude-code:1.0}
KEY=$(image_key "$IMAGE")
HOLD='while sleep 1000; do :; done'
R=rw
SUMMARY="$OUT_DIR/summary.txt"; : > "$SUMMARY"

has_way() { case " $WAYS " in *" $1 "*) return 0;; *) return 1;; esac; }

echo "T2 and T3 started at $(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "image: $IMAGE | ways: $WAYS | passes: $PASSES | version of the program: $CC_VERSION"
show_versions
echo "user of the job: $(id)"
if has_way B1 || has_way B1node || has_way B2; then install_cli; fi

start_origin
start_caches21
conf21
show_conf none; show_conf std

# ---------------------------------------------------------------------------
log "preparation on the job's machine (not part of a measured way)"
timed "pull of $IMAGE by the Docker of the job's machine" docker pull -q "$IMAGE"
echo "digests of $IMAGE: $(docker image inspect --format '{{json .RepoDigests}}' "$IMAGE")"
PLATFORM=$(cc_platform_for "$IMAGE")
SUM=$(cc_checksum "$PLATFORM"); SIZE=$(cc_size "$PLATFORM"); URL=$(cc_url "$PLATFORM")
echo "platform of the program for this image: $PLATFORM | size $SIZE bytes | sha256 $SUM"
echo "address of the program: $URL"
RUSER=$(docker image inspect --format '{{index .Config.Labels "devcontainer.metadata"}}' "$IMAGE" 2>/dev/null | jq -r '[.[] | .remoteUser | select(. != null)] | last // empty' 2>/dev/null || true)
U=${RUSER:-root}
if docker run --rm --entrypoint /bin/sh "$IMAGE" -c 'command -v bash >/dev/null && command -v curl >/dev/null' >/dev/null 2>&1; then HAS_SCRIPT_TOOLS=yes; else HAS_SCRIPT_TOOLS=no; fi
echo "the image holds bash and curl: $HAS_SCRIPT_TOOLS"
echo "user that the label of the image names: \"${RUSER}\" | user of the image: \"$(docker image inspect --format '{{.Config.User}}' "$IMAGE")\" | the tests ask for the version as: $U"

BIN_IMG=""; PREP_IMG=""
if has_way A6 || has_way B3copy || has_way C1; then
  timed "download and check of the program by the job's machine" cc_fetch_local "$PLATFORM"
  timed "build and push of the image that holds only the program" make_bin_image "$PLATFORM"
  BIN_IMG="origin:5000/inv21/claude-bin:$CC_VERSION-$PLATFORM"
  echo "image with only the program: $BIN_IMG | at origin: $(origin_packed inv21/claude-bin "$CC_VERSION-$PLATFORM")"
fi
if has_way C1; then
  ctx="$WORK_ROOT/ctx-prepared"; mkdir -p "$ctx"
  printf 'FROM %s\nCOPY --from=%s /claude /usr/local/bin/claude\n' "$IMAGE" "localhost:$PORT_ORIGIN/inv21/claude-bin:$CC_VERSION-$PLATFORM" > "$ctx/Dockerfile"
  timed "build of the prepared image" docker build -q -t "localhost:$PORT_ORIGIN/inv21/prepared-$KEY:$CC_VERSION" "$ctx"
  timed "push of the prepared image to origin" docker push -q "localhost:$PORT_ORIGIN/inv21/prepared-$KEY:$CC_VERSION"
  PREP_IMG="origin:5000/inv21/prepared-$KEY:$CC_VERSION"
  echo "prepared image: $PREP_IMG | at origin: $(origin_packed "inv21/prepared-$KEY" "$CC_VERSION")"
fi
df -h / | tail -n 1

# ---------------------------------------------------------------------------
# The parts of a way. Each returns 1 when a step failed, and 2 when the way
# cannot be tried in this image. WAY_NOTE says why.

pull_step() { step pull docker exec "$R" docker pull "$IMAGE"; }

start_steps() { # image [more options for docker run]
  local img=$1; shift
  step start docker exec "$R" docker run -d --name dc "$@" --entrypoint /bin/sh "$img" -c "$HOLD" || return 1
  step exec docker exec "$R" docker exec dc true || return 1
}

version_step() { # command...
  step version "$@" || return 1
  WAY_VERSION=$(tr -d '\r' < "$LAST_OUT" | tail -n 1 | cut -c1-80)
}

inside() { docker exec "$R" docker exec "$@"; }

runner_download() { # destination, a path under $WORK_ROOT
  local dest=$1
  step download docker exec "$R" sh -c "set -e; mkdir -p '$(dirname "$dest")'; wget -q -O '$dest' '$URL'; echo '$SUM  $dest' | sha256sum -c -; chmod 755 '$dest'"
}

DIRECT_DOWNLOAD="set -e; if command -v curl >/dev/null 2>&1; then curl -fsSL -o /usr/local/bin/claude '$URL'; else wget -q -O /usr/local/bin/claude '$URL'; fi; echo '$SUM  /usr/local/bin/claude' | sha256sum -c -; chmod 755 /usr/local/bin/claude"

way_base() {
  pull_step || return 1
  start_steps "$IMAGE" || return 1
}

way_A1root() { # the install script, as root
  if [ "$HAS_SCRIPT_TOOLS" != yes ]; then WAY_NOTE="the image has no bash or no curl, which the documented command needs"; return 2; fi
  pull_step || return 1
  start_steps "$IMAGE" || return 1
  step add docker exec "$R" docker exec -u root dc bash -c "set -o pipefail; curl -fsSL https://claude.ai/install.sh | bash -s -- $CC_VERSION" || return 1
  version_step docker exec "$R" docker exec -u root dc sh -c '$HOME/.local/bin/claude --version' || return 1
}

way_A1user() { # the install script, as the user that the image names
  if [ -z "$RUSER" ]; then WAY_NOTE="the image names no user that is not root"; return 2; fi
  if [ "$HAS_SCRIPT_TOOLS" != yes ]; then WAY_NOTE="the image has no bash or no curl, which the documented command needs"; return 2; fi
  pull_step || return 1
  start_steps "$IMAGE" || return 1
  step add docker exec "$R" docker exec -u "$RUSER" dc bash -c "set -o pipefail; curl -fsSL https://claude.ai/install.sh | bash -s -- $CC_VERSION" || return 1
  version_step docker exec "$R" docker exec -u "$RUSER" dc sh -c '$HOME/.local/bin/claude --version' || return 1
}

way_A2() { # npm inside
  pull_step || return 1
  start_steps "$IMAGE" || return 1
  if ! inside -u "$U" dc bash -lc 'command -v npm' >/dev/null 2>&1; then
    WAY_NOTE="the image has no npm for the user $U"; return 2
  fi
  step add docker exec "$R" docker exec -u "$U" dc bash -lc "npm install -g @anthropic-ai/claude-code@$CC_VERSION" || return 1
  version_step docker exec "$R" docker exec -u "$U" dc bash -lc 'claude --version' || return 1
}

way_A3() { # the package source of the makers, channel "stable"
  pull_step || return 1
  start_steps "$IMAGE" || return 1
  if inside dc sh -c 'command -v apt-get' >/dev/null 2>&1; then
    step add docker exec "$R" docker exec -u root dc bash -c 'set -e
      install -d -m 0755 /etc/apt/keyrings
      curl -fsSL https://downloads.claude.ai/keys/claude-code.asc -o /etc/apt/keyrings/claude-code.asc
      echo "deb [signed-by=/etc/apt/keyrings/claude-code.asc] https://downloads.claude.ai/claude-code/apt/stable stable main" > /etc/apt/sources.list.d/claude-code.list
      apt-get update
      DEBIAN_FRONTEND=noninteractive apt-get install -y claude-code' || return 1
  elif inside dc sh -c 'command -v apk' >/dev/null 2>&1; then
    step add docker exec "$R" docker exec -u root dc sh -c 'set -e
      wget -q -O /etc/apk/keys/claude-code.rsa.pub https://downloads.claude.ai/keys/claude-code.rsa.pub
      echo "https://downloads.claude.ai/claude-code/apk/stable" >> /etc/apk/repositories
      apk add bash claude-code' || return 1
  else
    WAY_NOTE="the image has neither apt-get nor apk"; return 2
  fi
  WAY_NOTE="channel stable; the version cannot be chosen in this way"
  version_step docker exec "$R" docker exec -u "$U" dc sh -c 'claude --version' || return 1
}

way_A4() { # a direct download inside, checked against the release list
  pull_step || return 1
  start_steps "$IMAGE" || return 1
  step add docker exec "$R" docker exec -u root dc sh -c "$DIRECT_DOWNLOAD" || return 1
  version_step docker exec "$R" docker exec -u "$U" dc sh -c 'claude --version' || return 1
}

way_A5cp() { # the runner downloads the program and copies it into the container
  local dest="$WORK_ROOT/dl-$CUR/claude"
  pull_step || return 1
  start_steps "$IMAGE" || return 1
  runner_download "$dest" || return 1
  step add docker exec "$R" docker cp "$dest" dc:/usr/local/bin/claude || return 1
  version_step docker exec "$R" docker exec -u "$U" dc sh -c 'claude --version' || return 1
}

way_A5mount() { # the runner downloads the program and mounts it read-only
  local dest="$WORK_ROOT/dl-$CUR/claude"
  pull_step || return 1
  runner_download "$dest" || return 1
  start_steps "$IMAGE" -v "$dest:/usr/local/bin/claude:ro" || return 1
  version_step docker exec "$R" docker exec -u "$U" dc sh -c 'claude --version' || return 1
}

way_A6() { # an image that holds only the program is mounted read-only
  pull_step || return 1
  step pullbin docker exec "$R" docker pull "$BIN_IMG" || return 1
  start_steps "$IMAGE" --mount "type=image,source=$BIN_IMG,target=/opt/claude-bin" || return 1
  version_step docker exec "$R" docker exec -u "$U" dc sh -c '/opt/claude-bin/claude --version' || return 1
}

cli_container() { docker exec "$R" docker ps -q --filter "label=devcontainer.local_folder=$1" | head -n 1; }

way_B1() { # the dev container CLI builds the feature of the makers on top of the image
  local ws="$WORK_ROOT/ws-$CUR/project" cid
  mkdir -p "$ws/.devcontainer"
  printf '{ "image": "%s", "features": { "%s": {} } }\n' "$IMAGE" "$FEATURE_OFFICIAL" > "$ws/.devcontainer/devcontainer.json"
  WAY_NOTE="the feature installs the newest version; build for the user number turned off"
  step up env DOCKER_HOST="$(rsock "$R")" devcontainer up --workspace-folder "$ws" --update-remote-user-uid-default never --log-level debug || return 1
  cid=$(cli_container "$ws")
  version_step docker exec "$R" docker exec -u "$U" "$cid" sh -c 'claude --version' || return 1
}

way_B1node() { # as B1, with the Node.js feature of the dev container project added, as the message of the feature of the makers says
  local ws="$WORK_ROOT/ws-$CUR/project" cid
  mkdir -p "$ws/.devcontainer"
  printf '{ "image": "%s", "features": { "ghcr.io/devcontainers/features/node:1": {}, "%s": {} } }\n' "$IMAGE" "$FEATURE_OFFICIAL" > "$ws/.devcontainer/devcontainer.json"
  WAY_NOTE="the feature installs the newest version; the Node.js feature is added; build for the user number turned off"
  step up env DOCKER_HOST="$(rsock "$R")" devcontainer up --workspace-folder "$ws" --update-remote-user-uid-default never --log-level debug || return 1
  cid=$(cli_container "$ws")
  version_step docker exec "$R" docker exec -u "$U" "$cid" bash -lc 'claude --version' || return 1
}

way_B2() { # the dev container CLI builds a feature of our own on top of the image
  local ws="$WORK_ROOT/ws-$CUR/project" cid f
  f="$ws/.devcontainer/claude-code-own"
  mkdir -p "$f"
  cat > "$f/devcontainer-feature.json" <<'EOF'
{
  "id": "claude-code-own",
  "version": "0.0.1",
  "name": "investigation test 21: one program",
  "options": {
    "version": { "type": "string", "default": "" },
    "checksum": { "type": "string", "default": "" }
  }
}
EOF
  cat > "$f/install.sh" <<'EOF'
#!/bin/sh
set -e
arch=$(uname -m); case "$arch" in x86_64) arch=x64;; aarch64|arm64) arch=arm64;; esac
if [ -e /etc/alpine-release ] || (ldd --version 2>&1 | grep -qi musl); then platform="linux-$arch-musl"; else platform="linux-$arch"; fi
url="https://downloads.claude.ai/claude-code-releases/$VERSION/$platform/claude"
if ! command -v curl >/dev/null 2>&1 && ! command -v wget >/dev/null 2>&1; then
  echo "no download tool in the image; installing curl"
  if command -v apt-get >/dev/null 2>&1; then
    apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends curl ca-certificates
  elif command -v apk >/dev/null 2>&1; then
    apk add --no-cache curl ca-certificates
  fi
fi
if command -v curl >/dev/null 2>&1; then curl -fsSL -o /usr/local/bin/claude "$url"; else wget -q -O /usr/local/bin/claude "$url"; fi
echo "$CHECKSUM  /usr/local/bin/claude" | sha256sum -c -
chmod 755 /usr/local/bin/claude
EOF
  chmod 755 "$f/install.sh"
  printf '{ "image": "%s", "features": { "./claude-code-own": { "version": "%s", "checksum": "%s" } } }\n' "$IMAGE" "$CC_VERSION" "$SUM" > "$ws/.devcontainer/devcontainer.json"
  WAY_NOTE="build for the user number turned off"
  step up env DOCKER_HOST="$(rsock "$R")" devcontainer up --workspace-folder "$ws" --update-remote-user-uid-default never --log-level debug || return 1
  cid=$(cli_container "$ws")
  version_step docker exec "$R" docker exec -u "$U" "$cid" sh -c 'claude --version' || return 1
}

way_B3run() { # a Dockerfile on top of the image, with a download in a RUN step
  local ctx="$WORK_ROOT/ctx-$CUR"
  mkdir -p "$ctx"
  printf 'FROM %s\nUSER root\nRUN %s\n' "$IMAGE" "$DIRECT_DOWNLOAD" > "$ctx/Dockerfile"
  step build docker exec "$R" docker build -t inv21-b3 "$ctx" || return 1
  start_steps inv21-b3 || return 1
  version_step docker exec "$R" docker exec -u "$U" dc sh -c 'claude --version' || return 1
}

way_B3copy() { # a Dockerfile on top of the image, with a copy out of the image that holds only the program
  local ctx="$WORK_ROOT/ctx-$CUR"
  mkdir -p "$ctx"
  printf 'FROM %s\nCOPY --from=%s /claude /usr/local/bin/claude\n' "$IMAGE" "$BIN_IMG" > "$ctx/Dockerfile"
  step build docker exec "$R" docker build -t inv21-b3 "$ctx" || return 1
  start_steps inv21-b3 || return 1
  version_step docker exec "$R" docker exec -u "$U" dc sh -c 'claude --version' || return 1
}

way_C1() { # an image that was prepared in advance and already holds the program
  step pull docker exec "$R" docker pull "$PREP_IMG" || return 1
  start_steps "$PREP_IMG" || return 1
  version_step docker exec "$R" docker exec -u "$U" dc sh -c 'claude --version' || return 1
}

# after_way: what is read after the measurement, before the runner is removed.
after_way() { # way
  local way=$1 n cid
  group "after $CUR: images, containers and requests in the runner"
  echo "images in the runner:"
  docker exec "$R" docker images -a --format '    {{.Repository}}:{{.Tag}} {{.ID}} {{.Size}}' 2>&1 || true
  echo "containers in the runner (the size is what the container wrote on top of its image):"
  docker exec "$R" docker ps -a -s --format '    {{.Names}} image={{.Image}} size={{.Size}}' 2>&1 || true
  cid=$(docker exec "$R" docker ps -q | head -n 1)
  if [ -n "$cid" ]; then
    echo "the program inside, as the user $U:"
    docker exec "$R" docker exec -u "$U" "$cid" sh -c 'for p in "$(command -v claude 2>/dev/null)" "$HOME/.local/bin/claude" /opt/claude-bin/claude; do [ -n "$p" ] && [ -e "$p" ] && ls -lL "$p"; done; echo "sh: command -v claude = $(command -v claude 2>/dev/null || echo not-found)"; echo "PATH=$PATH"' 2>&1 | sed 's/^/    /' || true
    docker exec "$R" docker exec -u "$U" "$cid" sh -c 'command -v bash >/dev/null 2>&1 && bash -lc "echo \"bash login shell: command -v claude = \$(command -v claude 2>/dev/null || echo not-found)\"" ; command -v bash >/dev/null 2>&1 && bash -ic "echo \"bash interactive shell: command -v claude = \$(command -v claude 2>/dev/null || echo not-found)\"" 2>/dev/null' 2>&1 | sed 's/^/    /' || true
    case "$way" in
      A1*) docker exec "$R" docker exec -u "$( [ "$way" = A1root ] && echo root || echo "$U" )" "$cid" sh -c 'du -sm "$HOME/.local" "$HOME/.claude" "$HOME/.claude.json" 2>/dev/null; ls -la "$HOME/.local/bin" 2>/dev/null' 2>&1 | sed 's/^/    /' || true ;;
    esac
    case "$way" in
      B*|C1) echo "the last layers of the image of the container:"; docker exec "$R" docker history --format '    {{.Size}} | {{.CreatedBy}}' "$(docker exec "$R" docker inspect --format '{{.Image}}' "$cid")" 2>&1 | head -n 6 | cut -c1-260 || true ;;
    esac
  fi
  echo "requests of the Docker of the runner in this run, by address:"
  docker logs "$R" 2>&1 | grep -F 'msg="do request"' | sed -E 's/.* url="?(https?:\/\/[^\/" ]+).*/\1/; t; s/.*span="([^"]*)".*/by the builder: \1/; t; s/.*/other/' | sort | uniq -c | sed 's/^/    /' || true
  endgroup
  for n in add build download; do
    if [ -f "$OUT_DIR/${CUR}-${n}.txt" ]; then show_out "$OUT_DIR/${CUR}-${n}.txt" 45; fi
  done
  if [ -f "$OUT_DIR/${CUR}-up.txt" ]; then
    echo "the last lines that the build steps printed:"
    grep -E '(^|\] )#[0-9]+ [0-9]+\.[0-9]+ ' "$OUT_DIR/${CUR}-up.txt" | sed -E 's/^\[[^]]*\] //' | cut -c1-240 | sed 's/^/    /' | tail -n 45 || true
    echo "steps of the dev container CLI with their times:"
    grep -E 'Start: Run: docker|Stop \([0-9]+ ms\): Run: docker|userEnvProbe|Start: Resolving Features|Stop \([0-9]+ ms\): Resolving' "$OUT_DIR/${CUR}-up.txt" | cut -c1-240 | sed 's/^/    /' | tail -n 40 || true
  fi
}

run_way() { # way pass
  local way=$1 pass=$2 conf=none rc=0 ok s total
  CUR="t2-$KEY-$way-$pass"
  case "$pass" in
    none) conf=none ;;
    empty) reset_caches; conf=std ;;
    filled) conf=std ;;
  esac
  log "WAY $way | pass $pass | image $IMAGE"
  start_runner "$R" "$conf"
  if [ ! -f "$OUT_DIR/runner-versions-shown" ]; then runner_versions "$R"; docker exec "$R" docker buildx ls 2>&1 | head -n 5 || true; : > "$OUT_DIR/runner-versions-shown"; fi
  steps_reset
  WAY_NOTE=""; WAY_VERSION=""
  load_start "$R"
  s=$(now)
  "way_$way" || rc=$?
  total=$(elapsed "$s")
  load_stop "T3 image=$IMAGE way=$way pass=$pass"
  case "$rc" in 0) ok=1 ;; 2) ok=not-possible ;; *) ok=0 ;; esac
  echo "RESULT T2 image=$IMAGE way=$way pass=$pass ok=$ok | total=$total | $(steps_line) | version-output=\"$WAY_VERSION\" | note=${WAY_NOTE:-none}"
  echo "$way $pass $ok $total $(steps_line) | $WAY_VERSION" >> "$SUMMARY"
  after_way "$way" || true
  remove_runner "$R"
}

for way in $WAYS; do
  for pass in $PASSES; do
    run_way "$way" "$pass"
  done
  df -h / | tail -n 1
done

log "summary for $IMAGE (way, pass, ok, total seconds, steps, version)"
cat "$SUMMARY"
log "T2 and T3 done"
