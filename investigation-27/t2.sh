#!/usr/bin/env bash
# investigation test 27, part T2.
# A small program with the Agent SDK runs on the machine of the job. It has one
# tool inside the program, and it starts Claude Code in a container with the
# hook "spawnClaudeCodeProcess".
set -uo pipefail
source "$(dirname "$0")/lib.sh"
SDK_VERSION=${SDK_VERSION:-0.3.345}
show_versions
need_credential CLAUDE_CODE_OAUTH_TOKEN
BIN=$(fetch_claude linux-x64) || exit 1
docker pull -q "$DEV_IMAGE" >/dev/null
echo "image: $(show_image "$DEV_IMAGE")"
chmod 777 "$WORK_ROOT"
B=inv27-t2
box "$B" "$DEV_IMAGE"
docker cp "$BIN" "$B:/usr/local/bin/claude" >/dev/null
echo "a program 'claude' on the machine of the job itself: $(command -v claude || echo none)"
echo "hostname of the machine of the job: $(hostname) | hostname of the container: $(docker exec "$B" hostname)"

APP="$INV_ROOT/t2-app"; mkdir -p "$APP"; cp "$LIB_DIR/t2/agent.mjs" "$APP/"
( cd "$APP" && npm init -y >/dev/null 2>&1 && npm install --no-audit --no-fund --omit=optional "@anthropic-ai/claude-agent-sdk@$SDK_VERSION" zod@4 2>&1 | tail -2 )
echo "installed: $(cd "$APP" && npm ls --depth=0 2>/dev/null | tail -n +2 | tr '\n' ' ') | node $(node --version)"
echo "the program of Claude Code that the SDK brings itself (left out on purpose): $(ls "$APP/node_modules/@anthropic-ai" | tr '\n' ' ')"

log "T2: the program runs on the outside, Claude Code inside the container"
s=$(now)
( cd "$APP" && INV27_BOX="$B" INV27_MARKER="marker-$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')" INV27_MODEL="$MODEL" timeout 300 node agent.mjs 2>&1 | cut -c1-1800 )
echo "RESULT T2 exit of the program=${PIPESTATUS[0]} seconds=$(elapsed "$s")"
echo "processes of Claude Code left inside: $(docker exec "$B" pgrep -c -x claude 2>/dev/null || echo 0)"
docker rm -fv "$B" >/dev/null 2>&1
echo "T2 done"
