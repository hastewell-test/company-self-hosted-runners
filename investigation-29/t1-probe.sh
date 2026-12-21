#!/usr/bin/env bash
# investigation test 29: prints named values that hold no secret.
out="${RUNNER_TEMP:-/tmp}/inv29-t1-probe.txt"
{
  for n in INV29_JOB_VAR INV29_STEP_VAR INV29_OUTER_VAR \
           GITHUB_ACTION_PATH GITHUB_ACTION GITHUB_ACTION_REPOSITORY GITHUB_ACTION_REF \
           CLAUDE_CODE_ENTRYPOINT CLAUDE_CODE_ACTION GITHUB_ACTION_INPUTS \
           TRIGGER_PHRASE LABEL_TRIGGER BRANCH_PREFIX BOT_ID BOT_NAME \
           ALLOW_FORK_PRS RESTRICT_UNTRUSTED_PRS CLASSIFY_INLINE_COMMENTS INCLUDE_FIX_LINKS \
           USE_COMMIT_SIGNING USE_STICKY_COMMENT TRACK_PROGRESS DISPLAY_REPORT; do
    if [ -n "${!n+x}" ]; then printf 'PROBE %s=[%s]\n' "$n" "${!n}"; else printf 'PROBE %s is not set\n' "$n"; fi
  done
  printf 'PROBE git user.name=[%s]\n' "$(git config user.name 2>/dev/null)"
  printf 'PROBE git user.email=[%s]\n' "$(git config user.email 2>/dev/null)"
  if [ -n "${GITHUB_ACTION_PATH:-}" ] && [ -f "$GITHUB_ACTION_PATH/src/entrypoints/run.ts" ]; then
    echo "PROBE the main program of the action is at GITHUB_ACTION_PATH: yes"
  else
    echo "PROBE the main program of the action is at GITHUB_ACTION_PATH: no"
  fi
  echo "PROBE cwd=[$PWD]"
} > "$out" 2>&1
echo "probe written"
