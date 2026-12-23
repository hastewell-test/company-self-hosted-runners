#!/usr/bin/env bash
# Shared helpers for the test of planning piece 09. Sourced by the host script.
# Taken from investigation-28/lib.sh of the branch investigation/28-runners, without every call that lists runners.
# No function here prints a key, a token or a runner configuration.

ORG="hastewell-test"
APP_ID="6070292"
INSTALLATION_ID="189293485"
GROUP_NAME_PUBLIC="member-hosted"
API="https://api.github.com"
RUNNER_VERSION="2.339.1"
RUNNER_SHA256_X64="54f810059f43463d2caf9d57fec2fc04fab8f57fd207c6d77be57ff7f07ba11f"
STATE="/opt/plan09"          # owned by the user of the host job, mode 700
DIST="$STATE/dist"           # the unpacked runner application
INNER_USER="inner"           # the user that runs our own runners
INNER_HOME="/home/inner"
NAME_PREFIX="planning-09-"
BASE_PATH="/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
INNER_PATH="$BASE_PATH"
INNER_UMASK="${INNER_UMASK:-022}"   # the file rights of what the runners write; the runs 1 and 2 had 000
GROUP_ID_PUBLIC="3"          # the number of the runner group "member-hosted"

ts() { date -u +%Y-%m-%dT%H:%M:%SZ; }
say() { echo "$(ts) $*"; }

prepare_machine() {
  sudo mkdir -p "$STATE" && sudo chown "$(id -u):$(id -g)" "$STATE" && chmod 700 "$STATE"
  if ! id "$INNER_USER" >/dev/null 2>&1; then
    sudo useradd -m -s /bin/bash "$INNER_USER"
    sudo usermod -aG docker "$INNER_USER" || true
  fi
  say "MACHINE label=${RUNNER_LABEL_NAME:-unknown} image_os=${ImageOS:-?} image_version=${ImageVersion:-?} kernel=$(uname -r) arch=$(uname -m) vendor=$(cat /sys/class/dmi/id/sys_vendor 2>/dev/null) cpus=$(nproc) mem_kb=$(awk '/MemTotal/{print $2}' /proc/meminfo)"
  say "MACHINE umask_of_the_host_job=$(umask) umask_for_the_runners=$INNER_UMASK default_rights_on_the_home_of_the_inner_user=$(sudo getfacl -p "$INNER_HOME" 2>/dev/null | grep -c '^default' || true)"
  say "MACHINE docker_server=$(docker version --format '{{.Server.Version}}' 2>/dev/null) docker_client=$(docker version --format '{{.Client.Version}}' 2>/dev/null) outer_runner_user=$(id -un):$(id -u) inner_user=$INNER_USER:$(id -u $INNER_USER) inner_groups=$(id -Gn $INNER_USER | tr ' ' ',')"
}

# Makes an installation access token from the key in the variable APP_KEY.
# The token goes to the file $STATE/token (mode 600). Prints only the status.
mint_token() {
  local key="$STATE/app.pem" now header payload sig jwt code
  ( umask 077; printf '%s\n' "$APP_KEY" > "$key" )
  now=$(date +%s)
  b64() { openssl base64 -A | tr '+/' '-_' | tr -d '='; }
  header=$(printf '{"alg":"RS256","typ":"JWT"}' | b64)
  payload=$(printf '{"iat":%d,"exp":%d,"iss":"%s"}' $((now-60)) $((now+480)) "$APP_ID" | b64)
  sig=$(printf '%s.%s' "$header" "$payload" | openssl dgst -sha256 -sign "$key" -binary 2>/dev/null | b64)
  rm -f "$key"
  if [ -z "$sig" ]; then say "TOKEN signing failed (the key could not be used)"; return 1; fi
  jwt="$header.$payload.$sig"
  code=$(curl -sS -o "$STATE/token.json" -w '%{http_code}' -X POST \
    -H "Authorization: Bearer $jwt" -H "Accept: application/vnd.github+json" -H "X-GitHub-Api-Version: 2022-11-28" \
    "$API/app/installations/$INSTALLATION_ID/access_tokens")
  if [ "$code" != "201" ]; then
    say "TOKEN request failed status=$code message=$(jq -r '.message // "none"' "$STATE/token.json" 2>/dev/null)"
    rm -f "$STATE/token.json"; return 1
  fi
  ( umask 077; jq -r '.token' "$STATE/token.json" > "$STATE/token" )
  echo "::add-mask::$(cat "$STATE/token")"
  say "TOKEN ok status=$code expires_at=$(jq -r '.expires_at' "$STATE/token.json") permissions=$(jq -c '.permissions' "$STATE/token.json") repository_selection=$(jq -r '.repository_selection' "$STATE/token.json")"
  rm -f "$STATE/token.json"
}

# gh_api METHOD PATH [JSON-BODY]   -> body in $STATE/last.json, status in $LAST_CODE
gh_api() {
  local method="$1" path="$2" body="${3:-}"
  local args=(-sS -o "$STATE/last.json" -w '%{http_code}' -X "$method"
    -H "Authorization: Bearer $(cat "$STATE/token")" -H "Accept: application/vnd.github+json" -H "X-GitHub-Api-Version: 2022-11-28")
  [ -n "$body" ] && args+=(-d "$body")
  : > "$STATE/last.json"
  LAST_CODE=$(curl "${args[@]}" "$API$path")
}

# set_runner_env DIR LINE  adds a line to the file .env of a runner (read at its start)
set_runner_env() { echo "$2" | sudo -u "$INNER_USER" tee -a "$1/.env" >/dev/null; }

# put_hook NAME  (content on stdin) -> a script of the inner user; prints its path
put_hook() {
  sudo -u "$INNER_USER" mkdir -p "$INNER_HOME/hooks"
  sudo -u "$INNER_USER" tee "$INNER_HOME/hooks/$1" >/dev/null
  sudo chmod 755 "$INNER_HOME/hooks/$1"
  echo "$INNER_HOME/hooks/$1"
}

# kill_runner LOGNAME  ends a runner and everything of it
kill_runner() {
  local pid; pid=$(cat "$STATE/$1.pid" 2>/dev/null) || return 0
  sudo pkill -KILL -P "$pid" 2>/dev/null; sudo kill -KILL "$pid" 2>/dev/null; true
}

install_runner_dist() {
  [ -x "$DIST/run.sh" ] && return 0
  local f="$STATE/runner.tgz"
  curl -sSL -o "$f" "https://github.com/actions/runner/releases/download/v$RUNNER_VERSION/actions-runner-linux-x64-$RUNNER_VERSION.tar.gz"
  echo "$RUNNER_SHA256_X64  $f" | sha256sum -c - >/dev/null || { say "RUNNER-DIST check sum does not match"; return 1; }
  mkdir -p "$DIST" && tar xzf "$f" -C "$DIST" && rm -f "$f"
  say "RUNNER-DIST version=$RUNNER_VERSION sha256=ok"
}

# new_runner_dir NAME -> a fresh copy of the runner application for one runner
new_runner_dir() {
  local d="$INNER_HOME/runners/$1"
  sudo mkdir -p "$INNER_HOME/runners"
  sudo rm -rf "$d"
  sudo cp -a "$DIST" "$d"
  sudo chown -R "$INNER_USER:$INNER_USER" "$d"
  if [ "$INNER_UMASK" != "000" ]; then sudo setfacl -R -b -k "$d" 2>/dev/null; sudo chmod -R go-w "$d"; fi
  echo "$d"
}

# as_inner DIR COMMAND...  runs a command as the inner user with a clean environment. The search path is $INNER_PATH.
as_inner() {
  local d="$1"; shift
  sudo -u "$INNER_USER" -H env -i HOME="$INNER_HOME" USER="$INNER_USER" LANG=C.UTF-8 \
    PATH="$INNER_PATH" \
    bash -c 'umask "$0"; cd "$1" && "${@:2}"' "$INNER_UMASK" "$d" "$@"
}

# put_secret_file DIR FILENAME  (content on stdin) -> a file only the inner user can read
put_secret_file() {
  sudo -u "$INNER_USER" bash -c 'umask 077; cat > "$0/$1"' "$1" "$2"
}

# register_classic DIR NAME LABELS GROUPNAME [extra config.sh options...]
# Afterward the number that GitHub gave the runner is in the file $STATE/NAME.id
register_classic() {
  local d="$1" name="$2" labels="$3" group="$4"; shift 4
  gh_api POST "/orgs/$ORG/actions/runners/registration-token"
  if [ "$LAST_CODE" != "201" ]; then say "REGISTER token status=$LAST_CODE message=$(jq -r '.message // "none"' "$STATE/last.json")"; return 1; fi
  echo "::add-mask::$(jq -r '.token' "$STATE/last.json")"
  jq -r '.token' "$STATE/last.json" | put_secret_file "$d" .regtoken
  : > "$STATE/last.json"
  as_inner "$d" bash -c 'ACTIONS_RUNNER_INPUT_TOKEN="$(cat .regtoken)" ./config.sh --unattended --url "https://github.com/'"$ORG"'" --name "$0" --labels "$1" --runnergroup "$2" --no-default-labels --disableupdate "${@:3}"; rc=$?; rm -f .regtoken; exit $rc' "$name" "$labels" "$group" "$@" 2>&1 | sed 's/^/  config: /'
  local rc=${PIPESTATUS[0]}
  local id; id=$(sudo cat "$d/.runner" 2>/dev/null | sed '1s/^\xEF\xBB\xBF//' | jq -r '.agentId // empty' 2>/dev/null)
  echo "$id" > "$STATE/$name.id"
  say "REGISTER classic name=$name id=${id:-unknown} labels=$labels group=$group options=$* exit=$rc"
  return $rc
}

# remove_runner NAME  removes one runner on GitHub by the number that it got when it was registered, and checks that it is gone
remove_runner() {
  local name="$1" id; id=$(cat "$STATE/$name.id" 2>/dev/null)
  if [ -z "$id" ]; then say "REMOVE name=$name has no number, nothing is removed"; return 1; fi
  gh_api DELETE "/orgs/$ORG/actions/runners/$id"
  say "REMOVE name=$name id=$id status=$LAST_CODE $(jq -r '.message // ""' "$STATE/last.json" 2>/dev/null)"
  gh_api GET "/orgs/$ORG/actions/runners/$id"
  say "REMOVE check name=$name id=$id status_of_a_read=$LAST_CODE (404 means that it is gone)"
}

# start_runner DIR LOGNAME  -> starts run.sh in the background; pid in $STATE/LOGNAME.pid
start_runner() {
  local d="$1" log="$STATE/$2.log"
  as_inner "$d" ./run.sh "${@:3}" > "$log" 2>&1 &
  echo $! > "$STATE/$2.pid"
  say "START runner dir=$d pid=$(cat "$STATE/$2.pid")"
}

# wait_log LOGNAME PATTERN SECONDS -> waits until the log of the runner shows the pattern
wait_log() {
  local end=$(( $(date +%s) + $3 ))
  until grep -q -- "$2" "$STATE/$1.log" 2>/dev/null; do
    [ "$(date +%s)" -ge "$end" ] && { say "WAIT $1 no \"$2\" after $3 s"; return 1; }
    sleep 2
  done
}

show_log() { echo "----- log of runner $1"; sed 's/^/  | /' "$STATE/$1.log"; echo "-----"; }

stop_runner() {
  local pid; pid=$(cat "$STATE/$1.pid" 2>/dev/null) || return 0
  local l; l=$(pgrep -u "$INNER_USER" -f "runners/$1/bin/Runner.Listener" | head -1)
  [ -n "$l" ] && sudo kill -INT "$l" 2>/dev/null
  local end=$(( $(date +%s) + 30 ))
  while kill -0 "$pid" 2>/dev/null && [ "$(date +%s)" -lt "$end" ]; do sleep 1; done
  kill -0 "$pid" 2>/dev/null && kill_runner "$1"
  true
}

# show_folders DIR  prints the folders of a runner around the working folder, with owner and links
show_folders() {
  sudo find "$1/_work" -maxdepth 4 -not -path '*/_actions/*' -not -path '*/_temp/*' -not -path '*/_tool/*' -not -path '*/.git/*' -printf '  %M %u:%g %P -> %l\n' | sed 's/ -> $//' | sort -k3
  sudo find "$1/_work/_PipelineMapping" -name '*.json' -exec cat {} \; 2>/dev/null | tr -d '\r' | sed 's/^/  tracking: /'
}

# ---- scale sets: a kept machine that gets a new registration for each job ----

# build_ssctl SRC  builds the test program for scale sets. The module check sums are in go.sum.
build_ssctl() {
  ( cd "$1/planning-09/ssctl" && GOTOOLCHAIN=auto GOFLAGS=-mod=readonly go build -o "$STATE/ssctl" . ) || { say "SSCTL build failed"; return 1; }
  say "SSCTL built go=$(cd "$1/planning-09/ssctl" && GOTOOLCHAIN=auto go version | awk '{print $3}') client=$(awk '$1=="require" && $2 ~ /scaleset/ {print $3}' "$1/planning-09/ssctl/go.mod")"
}

# put_spawn SRC TAG PATH  writes the script that starts the runner application for one job in the kept folder runners/TAG
put_spawn() {
  cat > "$STATE/spawn-$2.sh" <<SPAWN
#!/usr/bin/env bash
. "$1/planning-09/lib.sh"
INNER_PATH="$3"
d="\$INNER_HOME/runners/$2"
# the runner application of the job before must have ended
for i in \$(seq 1 60); do pgrep -u "\$INNER_USER" -f "runners/$2/bin/Runner.Listener" >/dev/null || break; sleep 1; done
cat | put_secret_file "\$d" .jit
echo "\$(ts) SPAWN name=\$1 waited=\${i}s kept_folder=\$d" >> "\$STATE/$2.log"
( as_inner "\$d" bash -c 'export ACTIONS_RUNNER_INPUT_JITCONFIG="\$(cat .jit)"; rm -f .jit; exec ./run.sh' >> "\$STATE/$2.log" 2>&1 </dev/null & ) >/dev/null 2>&1
echo "started"
SPAWN
}

# ss_start TAG args...  starts one scale set in the background. Log: $STATE/ss-TAG.log, control folder: $STATE/ctl-TAG
ss_start() {
  local tag="$1"; shift
  mkdir -p "$STATE/ctl-$tag"; rm -f "$STATE/ctl-$tag/stop"
  APP_KEY="$SSKEY" APP_CLIENT_ID="$APP_ID" APP_INSTALLATION_ID="$INSTALLATION_ID" "$STATE/ssctl" --url "https://github.com/$ORG" --group-id "$GROUP_ID_PUBLIC" \
    --control "$STATE/ctl-$tag" --spawn "$STATE/spawn-$tag.sh" "$@" >> "$STATE/ss-$tag.log" 2>&1 &
  echo $! > "$STATE/ss-$tag.pid"
  say "SS start tag=$tag $*"
}
ss_stop() {
  local pid; pid=$(cat "$STATE/ss-$1.pid" 2>/dev/null) || return 0
  echo 1 > "$STATE/ctl-$1/stop"
  local end=$(( $(date +%s) + 75 ))
  while kill -0 "$pid" 2>/dev/null && [ "$(date +%s)" -lt "$end" ]; do sleep 1; done
  kill -0 "$pid" 2>/dev/null && { kill -INT "$pid"; sleep 5; }
  say "SS stopped tag=$1"
}
# ss_wait TAG PATTERN SECONDS
ss_wait() {
  local end=$(( $(date +%s) + $3 ))
  until grep -q -- "$2" "$STATE/ss-$1.log" 2>/dev/null; do
    [ "$(date +%s)" -ge "$end" ] && { say "WAIT ss-$1: no \"$2\" after $3 s"; return 1; }
    sleep 2
  done
}
ss_show() { echo "----- log of scale set $1"; sed 's/^/  | /' "$STATE/ss-$1.log"; echo "-----"; }
