#!/usr/bin/env bash
# investigation test 27, part T1.
# Claude Code is started inside a container from the outside, with
# "docker exec -i" and plain streams. The environment starts at the smallest
# and grows one variable at a time. Then a clean end and a cancel are tried.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
need_credential CLAUDE_CODE_OAUTH_TOKEN
BIN=$(fetch_claude linux-x64) || exit 1
docker pull -q "$DEV_IMAGE" >/dev/null
echo "image: $(show_image "$DEV_IMAGE")"
chmod 777 "$WORK_ROOT"
B=inv27-t1
box "$B" "$DEV_IMAGE"
docker cp "$BIN" "$B:/usr/local/bin/claude"
U=vscode
echo "inside: user $U = $(docker exec -u $U $B id) | $(docker exec -u $U $B /usr/local/bin/claude --version)"
echo "environment that docker exec gives by itself (names only): $(docker exec -u $U $B env | cut -d= -f1 | sort | tr '\n' ' ')"

PROMPT_TOOL='Use the Bash tool once to run exactly this command: echo tool-ok-$((6*7)) . Then reply with one line that holds the output of the command.'

# keep <names...>: a shell line that removes every variable of the environment
# except the named ones, and then starts the program. No value is on a command line.
keep() {
  printf 'for v in $(env | cut -d= -f1); do case " %s " in *" $v "*) ;; *) unset "$v" 2>/dev/null ;; esac; done; exec /usr/local/bin/claude "$@"' "$*"
}
# envcase <label> <names to keep> : one short run with a tool call.
envcase() {
  local label=$1 names=$2 s rc
  log "T1 $label: the environment holds only: $names"
  s=$(now)
  echo "CLAUDE-START T1-$label"
  docker exec -i -u $U -w /work -e CLAUDE_CODE_OAUTH_TOKEN "$B" sh -c "$(keep $names)" claude \
    -p "$PROMPT_TOOL" "${OPTS[@]}" --allowedTools Bash </dev/null 2>&1 | summarize
  rc=${PIPESTATUS[0]}
  echo "RESULT T1 $label exit=$rc seconds=$(elapsed "$s")"
}
envcase only-credential "CLAUDE_CODE_OAUTH_TOKEN"
envcase plus-HOME "CLAUDE_CODE_OAUTH_TOKEN HOME"
envcase plus-HOME-PATH "CLAUDE_CODE_OAUTH_TOKEN HOME PATH"
log "T1 default: what docker exec gives by itself, plus the credential"
cc "T1 default-environment" "$B" $U -p "$PROMPT_TOOL" "${OPTS[@]}" --allowedTools Bash

leftovers() { docker exec "$B" ps -eo pid,ppid,user,etime,args | grep -E 'claude|sleep 1[0-9][0-9]' | grep -v grep | sed 's/^/    | /'; }

log "T1 clean end: input and output as streams of JSON lines; one message, then the input closes"
s=$(now)
echo "CLAUDE-START T1-clean-end"
printf '%s\n' '{"type":"user","message":{"role":"user","content":[{"type":"text","text":"Reply with the single word: ready"}]}}' \
  | docker exec -i -u $U -w /work -e CLAUDE_CODE_OAUTH_TOKEN "$B" claude -p --model "$MODEL" \
      --input-format stream-json --output-format stream-json --verbose --max-turns 2 2>&1 | summarize
rc=${PIPESTATUS[1]}
echo "RESULT T1 clean-end exit=$rc seconds=$(elapsed "$s")"
echo "RESULT T1 clean-end processes of Claude Code left inside: $(leftovers | wc -l)"; leftovers

# cancel <label> <signal> <mode>: starts a session that runs "sleep 150" with the
# Bash tool, waits until the sleep runs inside, then sends the signal to the
# "docker exec" program on the outside, as a cancelled job would. Then it looks
# inside for what is left.
cancel() {
  local label=$1 sig=$2 mode=$3 pid i out="$INV_ROOT/t1-cancel-$1.out"
  log "T1 cancel $label: signal $sig to docker exec on the outside (input: $mode)"
  local P='Use the Bash tool once to run exactly this command: sleep 150 . Then reply with the single word: done'
  echo "CLAUDE-START T1-cancel-$label"
  if [ "$mode" = stream ]; then
    ( printf '%s\n' "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":[{\"type\":\"text\",\"text\":\"$P\"}]}}"; sleep 300 ) \
      | docker exec -i -u $U -w /work -e CLAUDE_CODE_OAUTH_TOKEN "$B" claude -p --model "$MODEL" --allowedTools Bash \
          --input-format stream-json --output-format stream-json --verbose --max-turns 3 >"$out" 2>&1 &
  else
    docker exec -i -u $U -w /work -e CLAUDE_CODE_OAUTH_TOKEN "$B" claude -p "$P" "${OPTS[@]}" --allowedTools Bash </dev/null >"$out" 2>&1 &
  fi
  pid=$!
  sleep 1
  for i in $(seq 1 60); do docker exec "$B" pgrep -f 'sleep 150' >/dev/null 2>&1 && break; sleep 1; done
  echo "the sleep runs inside after about ${i}s. Inside, before the signal:"; leftovers
  echo "sending $sig to the docker exec program (pid $pid) on the outside"
  kill -s "$sig" "$pid" 2>/dev/null; sleep 3
  echo "docker exec on the outside still runs: $(kill -0 "$pid" 2>/dev/null && echo yes || echo no)"
  echo "RESULT T1 cancel-$label inside 3s after the signal: $(leftovers | wc -l) processes"; leftovers
  sleep 20
  echo "RESULT T1 cancel-$label inside 23s after the signal: $(leftovers | wc -l) processes"; leftovers
  echo "what the outside received:"; summarize < "$out" | cut -c1-400 | sed 's/^/    | /'
  # The end from the outside: stop the processes inside by name.
  docker exec "$B" pkill -TERM -x claude 2>/dev/null; sleep 3
  echo "RESULT T1 cancel-$label inside 3s after 'pkill -TERM claude' inside: $(leftovers | wc -l) processes"; leftovers
  docker exec "$B" pkill -KILL -f 'sleep 150' 2>/dev/null; docker exec "$B" pkill -KILL -x claude 2>/dev/null
  pkill -f 'sleep 300' 2>/dev/null || true
}
cancel plain-TERM TERM plain
cancel plain-INT INT plain
cancel stream-TERM TERM stream

log "T1 what Claude Code left in the home folder of the user inside (names only)"
docker exec -u $U "$B" sh -c 'ls -A ~ | tr "\n" " "; echo; ls -A ~/.claude 2>/dev/null | tr "\n" " "; echo'
docker rm -fv "$B" >/dev/null 2>&1
echo "T1 done"
