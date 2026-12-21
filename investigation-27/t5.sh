#!/usr/bin/env bash
# investigation test 27, part T5.
# Claude Code is started in a Linux container in four cases:
#   A  as root, with the mode of full freedom
#   B  as a user that is not root and has sudo without a password, same mode
#   C  as root, with a mode that denies and with allow rules for the tools
#   D  as a user that is not root and has no sudo, with the mode of full freedom
# For each case the log shows whether it starts and whether a command and a
# file write run without a question.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
need_credential CLAUDE_CODE_OAUTH_TOKEN
BIN=$(fetch_claude linux-x64) || exit 1
docker pull -q "$DEV_IMAGE" >/dev/null
echo "image: $(show_image "$DEV_IMAGE")"
chmod 777 "$WORK_ROOT"
B=inv27-t5
box "$B" "$DEV_IMAGE"
docker cp "$BIN" "$B:/usr/local/bin/claude" >/dev/null
docker exec -u 0 "$B" useradd -m -s /bin/bash plain
for u in root vscode plain; do
  echo "user $u: $(docker exec -u $u "$B" id) | sudo without a password: $(docker exec -u $u "$B" sh -c 'sudo -n true 2>/dev/null && echo yes || echo no')"
done

# t5 <case> <user> <options of the mode...>
t5() {
  local c=$1 u=$2; shift 2
  log "T5 case $c: user $u, options: $*"
  local P="Use the Bash tool once to run exactly this command: id -u; sudo -n id -u . Then use the Write tool to create the file /work/t5-$c.txt with the text ok. Then reply with one line that holds the output of the command."
  cc "T5-$c" "$B" "$u" -p "$P" "${OPTS[@]}" "$@"
  echo "RESULT T5-$c the file of the Write tool: $(docker exec "$B" sh -c "ls -ln /work/t5-$c.txt 2>&1 | cut -c1-120")"
}
t5 A-root-full-freedom root --dangerously-skip-permissions
t5 A2-root-full-freedom-as-a-mode root --permission-mode bypassPermissions
t5 B-user-with-sudo-full-freedom vscode --dangerously-skip-permissions
t5 C-root-mode-that-denies-with-allow-rules root --permission-mode dontAsk --allowedTools Bash Write Read Edit
t5 D-user-without-sudo-full-freedom plain --dangerously-skip-permissions
docker rm -fv "$B" >/dev/null 2>&1
echo "T5 done"
