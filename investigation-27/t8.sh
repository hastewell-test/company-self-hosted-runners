#!/usr/bin/env bash
# investigation test 27, part T8 (the part with marketplaces in folders).
# Two tiny plugins from two marketplaces are fetched outside the container, in
# three forms: a seed folder, plugin directories for one session, and a
# marketplace directory inside the working folder. The session of Claude Code
# runs inside a container that holds no access to GitHub. The first event of
# each session is read for the plugins that loaded and for those that failed.
# A last run fetches inside, from a public marketplace.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
need_credential CLAUDE_CODE_OAUTH_TOKEN
BIN=$(fetch_claude linux-x64) || exit 1
docker pull -q "$DEV_IMAGE" >/dev/null
echo "image: $(show_image "$DEV_IMAGE")"
chmod 777 "$WORK_ROOT"
U=vscode
export CC_BIN=/opt/claude/claude
MK="$LIB_DIR/marketplaces"
A=inv27-alpha@inv27-alpha-market
Z=inv27-beta@inv27-beta-market
P8='Give me the code of the plugin inv27-alpha and the code of the plugin inv27-beta. Each plugin has a skill named mark that holds its code. Reply with one line that holds the two codes.'
OUT="$INV_ROOT/t8-last.out"

# outside <args...>: the program of Claude Code on the machine of the job, with
# its own empty home folder and without any credential.
OUT_HOME="$INV_ROOT/t8-home"; mkdir -p "$OUT_HOME"
outside() { env -u CLAUDE_CODE_OAUTH_TOKEN HOME="$OUT_HOME" "$@" 2>&1 | cut -c1-400 | sed 's/^/    | /'; }

# newbox <name> [docker run args...]: a fresh dev container with the program
# from a read-only mount, and a clean working folder.
newbox() {
  local name=$1; shift
  sudo rm -rf "$WORK_ROOT/.claude" "$WORK_ROOT/.marketplaces"
  box "$name" "$DEV_IMAGE" -v "$BIN_ROOT/linux-x64:/opt/claude:ro" "$@"
}
# session <label> <box> [more options of claude...]
session() {
  local label=$1 b=$2; shift 2
  cc "T8-$label" "$b" $U -p "$P8" "${OPTS[@]}" --allowedTools Skill Read "$@" | tee "$OUT"
  local n=0; grep -q 'EVENT init:.*"name":"inv27-alpha"' "$OUT" && n=$((n+1)); grep -q 'EVENT init:.*"name":"inv27-beta"' "$OUT" && n=$((n+1))
  local codes=0; grep -q 'EVENT result:.*ALPHA-4127' "$OUT" && codes=$((codes+1)); grep -q 'EVENT result:.*BETA-9053' "$OUT" && codes=$((codes+1))
  local sk=0; grep -q 'EVENT init:.*plugin_skills=.*inv27-alpha:mark' "$OUT" && sk=$((sk+1)); grep -q 'EVENT init:.*plugin_skills=.*inv27-beta:mark' "$OUT" && sk=$((sk+1))
  echo "RESULT T8-$label plugins of the test in the first event: $n of 2 | their skills in the first event: $sk of 2 | codes in the answer: $codes of 2"
  LOADED=$n
}
settings_plugins='"enabledPlugins": { "inv27-alpha@inv27-alpha-market": true, "inv27-beta@inv27-beta-market": true }'
settings_markets='"extraKnownMarketplaces": { "inv27-alpha-market": { "source": { "source": "directory", "path": "/work/.marketplaces/alpha" } }, "inv27-beta-market": { "source": { "source": "directory", "path": "/work/.marketplaces/beta" } } }'
project_settings() { mkdir -p "$WORK_ROOT/.claude"; printf '{ %s }\n' "$1" > "$WORK_ROOT/.claude/settings.json"; chmod -R a+rX "$WORK_ROOT/.claude"; }
managed_settings() { printf '{ %s }\n' "$2" > "$INV_ROOT/t8-managed.json"; docker exec -u 0 "$1" mkdir -p /etc/claude-code; docker cp "$INV_ROOT/t8-managed.json" "$1:/etc/claude-code/managed-settings.json" >/dev/null; }

# The trigger file can name the parts to run, as "only=form1" (form1, form2, form3, last).
ONLY=$(grep -o 'only=[a-z0-9]*' "$LIB_DIR/trigger/t8.txt" 2>/dev/null | cut -d= -f2 || true)
want() { [ -z "$ONLY" ] || [ "$ONLY" = "$1" ]; }
echo "parts of this run: ${ONLY:-all}"

log "T8 outside: the check of the two marketplaces"
outside "$BIN" plugin validate "$MK/alpha"
outside "$BIN" plugin validate "$MK/beta"

if want form1; then
# ---------------------------------------------------------------- form 1
log "T8 form 1, outside: the seed folder is filled"
SEED="$INV_ROOT/t8-seed"; mkdir -p "$SEED"
s=$(now)
for m in alpha beta; do outside env CLAUDE_CODE_PLUGIN_CACHE_DIR="$SEED" "$BIN" plugin marketplace add "$MK/$m"; done
outside env CLAUDE_CODE_PLUGIN_CACHE_DIR="$SEED" "$BIN" plugin install "$A"
outside env CLAUDE_CODE_PLUGIN_CACHE_DIR="$SEED" "$BIN" plugin install "$Z"
echo "RESULT T8 form 1 filling the seed: seconds=$(elapsed "$s") size=$(du -sh "$SEED" | cut -f1)"
echo "the seed folder (4 levels):"; ( cd "$SEED" && find . -maxdepth 4 | sort | head -40 | sed 's/^/    | /' )
echo "the list of marketplaces in the seed:"; jq -c 'to_entries[] | {name: .key, source: .value.source, installLocation: .value.installLocation}' "$SEED/known_marketplaces.json" 2>&1 | sed 's/^/    | /'
chmod -R a+rX "$SEED"
SEED_ARGS=( -v "$SEED:/opt/claude-seed:ro" -e CLAUDE_CODE_PLUGIN_SEED_DIR=/opt/claude-seed )

log "T8 form 1a: only the seed is mounted (read-only); the plugins are turned on in the settings of the working folder"
newbox inv27-t8-1a "${SEED_ARGS[@]}"
project_settings "$settings_plugins"
session form-1a-seed-alone-project-settings inv27-t8-1a
docker rm -fv inv27-t8-1a >/dev/null 2>&1

log "T8 form 1b: only the seed is mounted (read-only); the plugins are turned on in managed settings"
newbox inv27-t8-1b "${SEED_ARGS[@]}"
managed_settings inv27-t8-1b "$settings_plugins"
session form-1b-seed-alone-managed-settings inv27-t8-1b
docker rm -fv inv27-t8-1b >/dev/null 2>&1

log "T8 form 1, outside: the seed is completed by hand. Each marketplace folder is copied to marketplaces/<name of the marketplace> in the seed"
cp -r "$MK/alpha" "$SEED/marketplaces/inv27-alpha-market"; cp -r "$MK/beta" "$SEED/marketplaces/inv27-beta-market"; chmod -R a+rX "$SEED"
echo "the seed folder (3 levels):"; ( cd "$SEED" && find . -maxdepth 3 | sort | head -40 | sed 's/^/    | /' )

log "T8 form 1c: only the seed that was completed by hand is mounted (read-only); settings of the working folder"
newbox inv27-t8-1c "${SEED_ARGS[@]}"
project_settings "$settings_plugins"
session form-1c-seed-completed-by-hand-project-settings-first-session inv27-t8-1c
session form-1c-seed-completed-by-hand-project-settings-second-session-in-the-same-container inv27-t8-1c
docker rm -fv inv27-t8-1c >/dev/null 2>&1

log "T8 form 1d: the same as 1c, with managed settings"
newbox inv27-t8-1d "${SEED_ARGS[@]}"
managed_settings inv27-t8-1d "$settings_plugins"
session form-1d-seed-completed-by-hand-managed-settings inv27-t8-1d
docker rm -fv inv27-t8-1d >/dev/null 2>&1

log "T8 form 1e: the same as 1c in a fresh container, with CLAUDE_CODE_SYNC_PLUGIN_INSTALL=1 (first session)"
newbox inv27-t8-1e "${SEED_ARGS[@]}" -e CLAUDE_CODE_SYNC_PLUGIN_INSTALL=1
project_settings "$settings_plugins"
session form-1e-seed-completed-by-hand-project-settings-wait-for-install inv27-t8-1e
docker rm -fv inv27-t8-1e >/dev/null 2>&1
fi

if want form2; then
# ---------------------------------------------------------------- form 2
log "T8 form 2a: the two plugin folders are mounted read-only and named with --plugin-dir"
PD="$INV_ROOT/t8-plugin-dirs"; mkdir -p "$PD"; cp -r "$MK/alpha/plugins/inv27-alpha" "$MK/beta/plugins/inv27-beta" "$PD/"; chmod -R a+rX "$PD"
newbox inv27-t8-2a -v "$PD:/opt/plugins:ro"
session form-2a-plugin-dir-flags inv27-t8-2a --plugin-dir /opt/plugins/inv27-alpha --plugin-dir /opt/plugins/inv27-beta
docker rm -fv inv27-t8-2a >/dev/null 2>&1

log "T8 form 2b: the same folders, named in the variable CLAUDE_CODE_PLUGIN_DIRS"
newbox inv27-t8-2b -v "$PD:/opt/plugins:ro" -e CLAUDE_CODE_PLUGIN_DIRS=/opt/plugins/inv27-alpha:/opt/plugins/inv27-beta
session form-2b-plugin-dirs-variable inv27-t8-2b
docker rm -fv inv27-t8-2b >/dev/null 2>&1
fi

if want form3; then
# ---------------------------------------------------------------- form 3
put_markets() { mkdir -p "$WORK_ROOT/.marketplaces"; cp -r "$MK/alpha" "$MK/beta" "$WORK_ROOT/.marketplaces/"; chmod -R a+rX "$WORK_ROOT/.marketplaces"; }
log "T8 form 3a: the two marketplace folders lie in the working folder; the settings of the working folder name them and turn the plugins on"
newbox inv27-t8-3a -e CLAUDE_CODE_SYNC_PLUGIN_INSTALL=1
put_markets; project_settings "$settings_markets, $settings_plugins"
session form-3a-folder-in-working-folder-project-settings inv27-t8-3a
L3A=$LOADED
docker rm -fv inv27-t8-3a >/dev/null 2>&1

log "T8 form 3b: the same, with the two keys in managed settings"
newbox inv27-t8-3b -e CLAUDE_CODE_SYNC_PLUGIN_INSTALL=1
put_markets; managed_settings inv27-t8-3b "$settings_markets, $settings_plugins"
session form-3b-folder-in-working-folder-managed-settings inv27-t8-3b
docker rm -fv inv27-t8-3b >/dev/null 2>&1

log "T8 form 3c: the same folders; inside, the two commands 'plugin marketplace add' and 'plugin install' are run before the session"
newbox inv27-t8-3c
put_markets
for m in alpha beta; do docker exec -u $U -w /work inv27-t8-3c $CC_BIN plugin marketplace add "/work/.marketplaces/$m" 2>&1 | cut -c1-300 | sed 's/^/    | /'; done
for p in "$A" "$Z"; do docker exec -u $U -w /work inv27-t8-3c $CC_BIN plugin install "$p" 2>&1 | cut -c1-300 | sed 's/^/    | /'; done
session form-3c-folder-in-working-folder-commands-inside inv27-t8-3c
docker rm -fv inv27-t8-3c >/dev/null 2>&1
fi

if want last; then
# ---------------------------------------------------------------- last run
log "T8 last run: the fetch happens inside, from a public marketplace at GitHub, without any access to GitHub"
newbox inv27-t8-4
echo "inside: git $(docker exec -u $U inv27-t8-4 git --version) | names in the environment that hold a token for GitHub: $(docker exec -u $U inv27-t8-4 env | cut -d= -f1 | grep -E 'GH_|GITHUB' | tr '\n' ' ' || true)(end)"
s=$(now)
docker exec -u $U -w /work inv27-t8-4 $CC_BIN plugin marketplace add anthropics/claude-plugins-official 2>&1 | cut -c1-400 | sed 's/^/    | /'
echo "RESULT T8 last run 'marketplace add' as it comes: exit=${PIPESTATUS[0]} seconds=$(elapsed "$s")"
if ! docker exec -u $U inv27-t8-4 test -s /home/vscode/.claude/plugins/known_marketplaces.json; then
  s=$(now)
  docker exec -u $U -w /work -e CLAUDE_CODE_PLUGIN_PREFER_HTTPS=1 inv27-t8-4 $CC_BIN plugin marketplace add anthropics/claude-plugins-official 2>&1 | cut -c1-400 | sed 's/^/    | /'
  echo "RESULT T8 last run 'marketplace add' with CLAUDE_CODE_PLUGIN_PREFER_HTTPS=1: exit=${PIPESTATUS[0]} seconds=$(elapsed "$s")"
fi
s=$(now)
docker exec -u $U -w /work -e CLAUDE_CODE_PLUGIN_PREFER_HTTPS=1 inv27-t8-4 $CC_BIN plugin install commit-commands@claude-plugins-official 2>&1 | cut -c1-400 | sed 's/^/    | /'
echo "RESULT T8 last run 'plugin install': exit=${PIPESTATUS[0]} seconds=$(elapsed "$s") | size of the plugins folder inside: $(docker exec -u $U inv27-t8-4 du -sh /home/vscode/.claude/plugins 2>/dev/null | cut -f1)"
cc "T8-last-run-fetched-inside" inv27-t8-4 $U -p "Reply with the single word: ready" "${OPTS[@]}" | tee "$OUT"
echo "RESULT T8-last-run the plugin commit-commands in the first event: $(grep -c 'EVENT init:.*"name":"commit-commands"' "$OUT")"
docker rm -fv inv27-t8-4 >/dev/null 2>&1
fi
echo "T8 done"
