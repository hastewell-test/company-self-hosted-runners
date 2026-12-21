#!/usr/bin/env bash
# investigation test 27, part T7.
# Claude Code is started from a place that it cannot write: a read-only bind
# mount, and an image mount. The updates are turned off. One more start leaves
# the updates on, to see what the program then does.
# T7_SESSIONS=yes runs short sessions; with "no" only the program is started
# for its version (no credential is used then).
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
[ "${T7_SESSIONS:-no}" = yes ] && need_credential CLAUDE_CODE_OAUTH_TOKEN
BIN=$(fetch_claude linux-x64) || exit 1
docker pull -q "$DEV_IMAGE" >/dev/null
echo "image: $(show_image "$DEV_IMAGE")"
chmod 777 "$WORK_ROOT"
U=vscode
export CC_BIN=/opt/claude/claude

# The image that holds only the program, for the image mount.
CTX="$INV_ROOT/t7-image"; mkdir -p "$CTX"; cp "$BIN" "$CTX/claude"
printf 'FROM scratch\nCOPY --chmod=755 claude /claude\n' > "$CTX/Dockerfile"
s=$(now); docker build -q -t inv27-claude:only "$CTX" >/dev/null 2>&1; echo "RESULT T7 build of the image with only the program: rc=$? seconds=$(elapsed "$s") size=$(docker image inspect --format '{{.Size}}' inv27-claude:only 2>/dev/null)"

# t7 <tag> <docker run args...>
t7() {
  local tag=$1 b="inv27-t7-$1" s out rc; shift
  log "T7 [$tag]: dev container with ($*)"
  if ! out=$(box "$b" "$DEV_IMAGE" "$@" 2>&1); then echo "RESULT T7-$tag container did NOT start: $(echo "$out" | tr '\n' ' ' | cut -c1-500)"; return; fi
  echo "the mount, seen inside: $(docker exec "$b" sh -c 'grep " /opt/claude " /proc/self/mountinfo | cut -d" " -f5-12 | cut -c1-200; ls -ln /opt/claude | tail -n +2 | tr "\n" ";"')"
  echo "RESULT T7-$tag root inside can write the place: $(docker exec -u 0 "$b" sh -c 'touch /opt/claude/inv27-write-test 2>&1 && echo YES || echo no' | tr '\n' ' ')"
  echo "inside, variables about updates (names only): $(docker exec "$b" env | cut -d= -f1 | grep -E 'UPDATE|CLAUDE' | tr '\n' ' ')"
  s=$(now); out=$(docker exec -u $U -w /work "$b" $CC_BIN --version 2>&1); rc=$?
  echo "RESULT T7-$tag version: rc=$rc seconds=$(elapsed "$s") | $(echo "$out" | tr '\n' ' ' | cut -c1-300)"
  s=$(now); docker exec -u $U -w /work "$b" $CC_BIN --version >/dev/null 2>&1; echo "RESULT T7-$tag version, second start: seconds=$(elapsed "$s")"
  if [ "${T7_SESSIONS:-no}" = yes ]; then
    cc "T7-$tag session" "$b" $U -p "$PROMPT_TOOL" "${OPTS[@]}" --allowedTools Bash
    sleep 15
    echo "RESULT T7-$tag version after the session and 15 seconds: $(docker exec -u $U "$b" $CC_BIN --version 2>&1 | tr '\n' ' ') | processes of the program still there: $(docker exec "$b" pgrep -c -x claude 2>/dev/null || echo 0)"
  fi
  echo "what the program left in the home folder of $U (names only):"; home_names "$b" $U
  echo "a program on the search path of $U: $(docker exec -u $U "$b" sh -c 'command -v claude || echo none')"
  docker rm -fv "$b" >/dev/null 2>&1
}
t7 bind-read-only -v "$BIN_ROOT/linux-x64:/opt/claude:ro" -e DISABLE_AUTOUPDATER=1
t7 image-mount --mount type=image,source=inv27-claude:only,target=/opt/claude -e DISABLE_AUTOUPDATER=1
t7 bind-read-only-updates-left-on -v "$BIN_ROOT/linux-x64:/opt/claude:ro"
echo "T7 done"
