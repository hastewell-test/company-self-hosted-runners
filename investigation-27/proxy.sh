#!/usr/bin/env bash
# investigation test 27, the proxy way (parts T8 and T11).
# Claude Code runs in a container with the address of a small proxy and a value
# that is not the credential. The proxy runs outside that container, holds the
# real credential and puts it into each request. A whole session with tools runs.
# PROXY_KIND=subscription : the real value is in CLAUDE_CODE_OAUTH_TOKEN of the job
# PROXY_KIND=api-key      : the real value is in ANTHROPIC_API_KEY of the job
# No step prints a value, a part of one, a length, or an environment.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
KIND=${PROXY_KIND:-subscription}
PLACEHOLDER=placeholder-not-a-credential
NGINX_IMAGE=${NGINX_IMAGE:-nginx:stable-alpine}
show_versions
case "$KIND" in
  subscription) REAL_NAME=CLAUDE_CODE_OAUTH_TOKEN; HEADERS='proxy_set_header Authorization "Bearer ${REAL_CREDENTIAL}";' ;;
  api-key)      REAL_NAME=ANTHROPIC_API_KEY;       HEADERS='proxy_set_header x-api-key "${REAL_CREDENTIAL}"; proxy_set_header Authorization "";' ;;
  *) echo "unknown kind"; exit 1 ;;
esac
need_credential "$REAL_NAME"
BIN=$(fetch_claude linux-x64) || exit 1
docker pull -q "$DEV_IMAGE" >/dev/null; docker pull -q "$NGINX_IMAGE" >/dev/null
echo "image: $(show_image "$DEV_IMAGE")"
echo "image of the proxy: $(show_image "$NGINX_IMAGE") | $(docker run --rm --entrypoint nginx "$NGINX_IMAGE" -v 2>&1)"
chmod 777 "$WORK_ROOT"

# The settings of the proxy. The start program of the image puts the variable
# REAL_CREDENTIAL of the proxy container into this file, inside that container.
# The log of the proxy shows for each request only: method, path, status, and
# whether the request came with the placeholder, with nothing, or with another value.
TPL="$INV_ROOT/proxy.conf.template"
cat > "$TPL" <<CONF
map \$http_authorization \$inv27_auth { default "other"; "" "none"; "Bearer $PLACEHOLDER" "placeholder"; }
map \$http_x_api_key \$inv27_key { default "other"; "" "none"; "$PLACEHOLDER" "placeholder"; }
map \$http_anthropic_beta \$inv27_beta { default "no-oauth-value"; "~oauth" "has-oauth-value"; }
log_format inv27 'PROXY \$request_method \$uri status=\$status came-with: authorization=\$inv27_auth x-api-key=\$inv27_key anthropic-beta=\$inv27_beta';
server {
  listen 8080;
  access_log /var/log/nginx/inv27.log inv27;
  client_max_body_size 50m;
  location / {
    proxy_pass https://api.anthropic.com;
    proxy_ssl_server_name on;
    proxy_set_header Host api.anthropic.com;
    $HEADERS
    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_buffering off;
    proxy_read_timeout 300s;
  }
}
CONF
docker network create inv27-net >/dev/null 2>&1 || true
docker rm -fv inv27-proxy >/dev/null 2>&1 || true
REAL_CREDENTIAL="${!REAL_NAME}" docker run -d --name inv27-proxy --network inv27-net -e REAL_CREDENTIAL \
  -v "$TPL:/etc/nginx/templates/default.conf.template:ro" "$NGINX_IMAGE" >/dev/null
for i in $(seq 1 20); do docker exec inv27-proxy sh -c 'wget -q -O /dev/null -T 2 http://127.0.0.1:8080/ 2>/dev/null; [ -s /var/log/nginx/inv27.log ]' && break; sleep 0.5; done
echo "RESULT proxy ($KIND) started: $(docker inspect --format '{{.State.Status}}' inv27-proxy) | settings loaded without an error: $(docker exec inv27-proxy nginx -t 2>&1 | grep -c successful)"
docker exec inv27-proxy sh -c ': > /var/log/nginx/inv27.log'

B=inv27-proxy-box
box "$B" "$DEV_IMAGE" --network inv27-net
docker cp "$BIN" "$B:/usr/local/bin/claude" >/dev/null
if [ "$KIND" = subscription ]; then INSIDE_NAME=CLAUDE_CODE_OAUTH_TOKEN; else INSIDE_NAME=ANTHROPIC_API_KEY; fi
CC_ENV=( -e "$INSIDE_NAME=$PLACEHOLDER" -e ANTHROPIC_BASE_URL=http://inv27-proxy:8080 )
if [ -n "${INV27_EXTRA_ENV_NAME:-}" ]; then CC_ENV+=( -e "$INV27_EXTRA_ENV_NAME" ); fi
echo "inside the container of Claude Code: the variable $INSIDE_NAME is the placeholder: $(docker exec "${CC_ENV[@]}" "$B" sh -c "[ \"\$$INSIDE_NAME\" = $PLACEHOLDER ] && echo yes || echo NO") | other names with a credential inside: $(docker exec "${CC_ENV[@]}" "$B" env | cut -d= -f1 | grep -E 'TOKEN|KEY|SECRET' | grep -v "^$INSIDE_NAME\$" | tr '\n' ' ')(end)"
echo "RESULT the proxy is reached from inside: http code $(docker exec "$B" curl -s -m 10 -o /dev/null -w '%{http_code}' http://inv27-proxy:8080/)"

log "proxy way ($KIND): a whole session with tools"
P="Use the Bash tool once to run exactly this command: echo tool-ok-\$((6*7)) . Then use the Write tool to create the file /work/proxy-$KIND.txt with the text ok. Then reply with one line that holds the output of the command."
cc "proxy-$KIND" "$B" vscode -p "$P" "${OPTS[@]}" --allowedTools Bash Write
echo "RESULT proxy-$KIND the file of the Write tool: $(docker exec "$B" sh -c "ls -ln /work/proxy-$KIND.txt 2>&1 | cut -c1-120")"
echo "what the proxy saw (each kind of line with its count):"
docker exec inv27-proxy sh -c 'sort /var/log/nginx/inv27.log | uniq -c | sort -rn | head -40' | sed 's/^/    | /'
echo "errors of the proxy (count of lines): $(docker logs inv27-proxy 2>&1 | grep -c '\[error\]')"
docker rm -fv "$B" inv27-proxy >/dev/null 2>&1; docker network rm inv27-net >/dev/null 2>&1
echo "proxy way ($KIND) done"
