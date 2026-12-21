#!/usr/bin/env bash
# investigation test 27, part T3.
# A small tool server with an HTTP address runs on the machine of the job.
# Claude Code inside a container calls its one tool.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
MCP_SDK_VERSION=${MCP_SDK_VERSION:-1.32.3}
show_versions
need_credential CLAUDE_CODE_OAUTH_TOKEN
BIN=$(fetch_claude linux-x64) || exit 1
docker pull -q "$DEV_IMAGE" >/dev/null
echo "image: $(show_image "$DEV_IMAGE")"
chmod 777 "$WORK_ROOT"

APP="$INV_ROOT/t3-app"; mkdir -p "$APP"; cp "$LIB_DIR/t3/server.mjs" "$APP/"
( cd "$APP" && npm init -y >/dev/null 2>&1 && npm install --no-audit --no-fund "@modelcontextprotocol/sdk@$MCP_SDK_VERSION" zod@4 2>&1 | tail -2 )
echo "installed: $(cd "$APP" && npm ls --depth=0 2>/dev/null | tail -n +2 | tr '\n' ' ') | node $(node --version)"

# The server listens only on the address that the containers of the default
# network of Docker see as the machine of the job.
GW=$(docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}')
PORT=8765
MARKER_T3="marker-$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')"
BEARER_T3="test-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
( cd "$APP" && INV27_HOST="$GW" INV27_PORT=$PORT INV27_MARKER="$MARKER_T3" INV27_BEARER="$BEARER_T3" node server.mjs >"$INV_ROOT/t3-server.log" 2>&1 ) &
for i in $(seq 1 20); do grep -q LISTENING "$INV_ROOT/t3-server.log" 2>/dev/null && break; sleep 0.5; done
echo "server: $(head -1 "$INV_ROOT/t3-server.log") | hostname of the machine of the job: $(hostname)"

B=inv27-t3
box "$B" "$DEV_IMAGE" --add-host=host.docker.internal:host-gateway
docker cp "$BIN" "$B:/usr/local/bin/claude" >/dev/null
echo "hostname of the container: $(docker exec "$B" hostname) | host.docker.internal inside: $(docker exec "$B" getent hosts host.docker.internal | tr -s ' ')"
echo "RESULT T3 the address is reached from inside: http code $(docker exec "$B" curl -s -m 5 -o /dev/null -w '%{http_code}' "http://host.docker.internal:$PORT/health")"
echo "RESULT T3 the tool address without the header: http code $(docker exec "$B" curl -s -m 5 -o /dev/null -w '%{http_code}' -X POST "http://host.docker.internal:$PORT/mcp")"

# The settings of the tool server for Claude Code, as a file in the working folder.
cat > "$WORK_ROOT/mcp-t3.json" <<JSON
{"mcpServers":{"outside":{"type":"http","url":"http://host.docker.internal:$PORT/mcp","headers":{"Authorization":"Bearer $BEARER_T3"}}}}
JSON
chmod 644 "$WORK_ROOT/mcp-t3.json"

log "T3: Claude Code inside calls the tool of the server on the outside"
cc "T3" "$B" vscode -p "Call the tool get_marker once. Then reply with one line that holds the marker text it returned." "${OPTS[@]}" \
  --mcp-config /work/mcp-t3.json --strict-mcp-config --allowedTools mcp__outside__get_marker
echo "the marker that only the server on the outside holds ends with: ${MARKER_T3: -4}"
echo "what the server on the outside saw:"; sed 's/^/    | /' "$INV_ROOT/t3-server.log" | cut -c1-300
pkill -f "node server.mjs" 2>/dev/null || true
docker rm -fv "$B" >/dev/null 2>&1
echo "T3 done"
