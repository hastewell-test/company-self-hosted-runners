#!/usr/bin/env bash
# investigation test 27, part T17, one more case for Alpine without Bash:
# the variable SHELL names the shell that Alpine brings (/bin/sh).
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
need_credential CLAUDE_CODE_OAUTH_TOKEN
MUSL=$(fetch_claude linux-x64-musl) || exit 1
chmod 777 "$WORK_ROOT"
docker pull -q alpine:3.23 >/dev/null
echo "image: $(show_image alpine:3.23)"
B=inv27-t17b
box "$B" alpine:3.23 -e SHELL=/bin/sh
docker cp "$MUSL" "$B:/usr/local/bin/claude" >/dev/null
echo "inside: SHELL=$(docker exec "$B" sh -c 'echo $SHELL') | /bin/sh is $(docker exec "$B" readlink -f /bin/sh) | bash: $(docker exec "$B" sh -c 'command -v bash || echo none')"
log "T17 [alpine-as-it-comes-with-SHELL]: Alpine without Bash, with SHELL=/bin/sh"
cc "T17-alpine-as-it-comes-with-SHELL session" "$B" 0 -p "$PROMPT_TOOL" "${OPTS[@]}" --allowedTools Bash
docker rm -fv "$B" >/dev/null 2>&1
echo "T17b done"
