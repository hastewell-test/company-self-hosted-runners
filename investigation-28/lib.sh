#!/usr/bin/env bash
# Shared helpers for the investigation tests 28. Sourced by the test scripts.
# No function here prints a key, a token or a runner configuration.

ORG="hastewell-test"
APP_ID="6070292"
INSTALLATION_ID="189293485"
GROUP_ID_PUBLIC="3"          # runner group "member-hosted"
GROUP_NAME_PUBLIC="member-hosted"
GROUP_ID_DEFAULT="1"
API="https://api.github.com"
RUNNER_VERSION="2.339.1"
RUNNER_SHA256_X64="54f810059f43463d2caf9d57fec2fc04fab8f57fd207c6d77be57ff7f07ba11f"
STATE="/opt/inv28"           # owned by the user of the job, mode 700
DIST="$STATE/dist"           # the unpacked runner application
INNER_USER="inner"           # the user that runs our own runners
INNER_HOME="/home/inner"
NAME_PREFIX="investigation-28-"

ts() { date -u +%Y-%m-%dT%H:%M:%SZ; }
say() { echo "$(ts) $*"; }

prepare_machine() {
  sudo mkdir -p "$STATE" && sudo chown "$(id -u):$(id -g)" "$STATE" && chmod 700 "$STATE"
  if ! id "$INNER_USER" >/dev/null 2>&1; then
    sudo useradd -m -s /bin/bash "$INNER_USER"
    sudo usermod -aG docker "$INNER_USER" || true
  fi
  say "MACHINE label=${RUNNER_LABEL_NAME:-unknown} image_os=${ImageOS:-?} image_version=${ImageVersion:-?} kernel=$(uname -r) arch=$(uname -m) vendor=$(cat /sys/class/dmi/id/sys_vendor 2>/dev/null) cpus=$(nproc) mem_kb=$(awk '/MemTotal/{print $2}' /proc/meminfo)"
  say "MACHINE docker_server=$(docker version --format '{{.Server.Version}}' 2>/dev/null) docker_client=$(docker version --format '{{.Client.Version}}' 2>/dev/null) outer_runner_user=$(id -un):$(id -u) inner_user=$INNER_USER:$(id -u $INNER_USER)"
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

# Lists the runners of the organization. Prints one line for each.
list_runners() {
  local tag="${1:-LIST}"
  gh_api GET "/orgs/$ORG/actions/runners?per_page=100"
  if [ "$LAST_CODE" != "200" ]; then say "$tag runners status=$LAST_CODE message=$(jq -r '.message // "none"' "$STATE/last.json")"; return 1; fi
  say "$tag runners total_count=$(jq -r '.total_count' "$STATE/last.json")"
  # the name and the labels are printed only for the runners of this piece
  jq -r --arg p "$NAME_PREFIX" '.runners[] | if (.name|startswith($p)) then "  runner id=\(.id) name=\(.name) status=\(.status) busy=\(.busy) labels=\([.labels[] | "\(.name)(\(.type))"] | join(","))" else "  runner id=\(.id) (not registered by these tests) status=\(.status)" end' "$STATE/last.json"
}

runner_id_by_name() {
  gh_api GET "/orgs/$ORG/actions/runners?per_page=100&name=$1"
  jq -r --arg n "$1" '.runners[] | select(.name==$n) | .id' "$STATE/last.json" | head -1
}

# remove_my_runners [PART]  removes every runner of this piece whose name holds PART (for example the number of the run)
remove_my_runners() {
  local part="${1:-}"
  gh_api GET "/orgs/$ORG/actions/runners?per_page=100"
  [ "$LAST_CODE" = "200" ] || { say "CLEAN list status=$LAST_CODE"; return 1; }
  local ids
  ids=$(jq -r --arg p "$NAME_PREFIX" --arg q "$part" '.runners[] | select((.name|startswith($p)) and (.name|contains($q))) | "\(.id) \(.name)"' "$STATE/last.json")
  [ -z "$ids" ] && { say "CLEAN nothing to remove"; return 0; }
  while read -r id name; do
    gh_api DELETE "/orgs/$ORG/actions/runners/$id"
    say "CLEAN remove id=$id name=$name status=$LAST_CODE $(jq -r '.message // ""' "$STATE/last.json" 2>/dev/null)"
  done <<< "$ids"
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
  sudo chown -R "$INNER_USER:$INNER_USER" "$INNER_HOME/runners"
  echo "$d"
}

# as_inner DIR COMMAND...  runs a command as the inner user with a clean environment
as_inner() {
  local d="$1"; shift
  sudo -u "$INNER_USER" -H env -i HOME="$INNER_HOME" USER="$INNER_USER" LANG=C.UTF-8 \
    PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    bash -c 'cd "$0" && "$@"' "$d" "$@"
}

# put_secret_file DIR FILENAME  (content on stdin) -> a file only the inner user can read
put_secret_file() {
  sudo -u "$INNER_USER" bash -c 'umask 077; cat > "$0/$1"' "$1" "$2"
}

# register_classic DIR NAME LABELS GROUPNAME [extra config.sh options...]
register_classic() {
  local d="$1" name="$2" labels="$3" group="$4"; shift 4
  gh_api POST "/orgs/$ORG/actions/runners/registration-token"
  if [ "$LAST_CODE" != "201" ]; then say "REGISTER token status=$LAST_CODE message=$(jq -r '.message // "none"' "$STATE/last.json")"; return 1; fi
  echo "::add-mask::$(jq -r '.token' "$STATE/last.json")"
  jq -r '.token' "$STATE/last.json" | put_secret_file "$d" .regtoken
  : > "$STATE/last.json"
  as_inner "$d" bash -c 'ACTIONS_RUNNER_INPUT_TOKEN="$(cat .regtoken)" ./config.sh --unattended --url "https://github.com/'"$ORG"'" --name "$0" --labels "$1" --runnergroup "$2" --no-default-labels --disableupdate "${@:3}"; rc=$?; rm -f .regtoken; exit $rc' "$name" "$labels" "$group" "$@" 2>&1 | sed 's/^/  config: /'
  local rc=${PIPESTATUS[0]}
  say "REGISTER classic name=$name labels=$labels group=$group options=$* exit=$rc"
  return $rc
}

# register_jit DIR NAME LABELS-JSON GROUPID -> the configuration lies in DIR/.jit
register_jit() {
  local d="$1" name="$2" labels="$3" group="$4"
  gh_api POST "/orgs/$ORG/actions/runners/generate-jitconfig" "{\"name\":\"$name\",\"runner_group_id\":$group,\"labels\":$labels,\"work_folder\":\"_work\"}"
  if [ "$LAST_CODE" != "201" ]; then say "REGISTER jit status=$LAST_CODE message=$(jq -r '.message // "none"' "$STATE/last.json")"; return 1; fi
  jq -r '.encoded_jit_config' "$STATE/last.json" | put_secret_file "$d" .jit
  say "REGISTER jit name=$name id=$(jq -r '.runner.id' "$STATE/last.json") labels=$(jq -c '[.runner.labels[]|"\(.name)(\(.type))"]' "$STATE/last.json") status=$LAST_CODE"
  : > "$STATE/last.json"
}

# start_runner DIR LOGNAME [jit]  -> starts run.sh in the background; pid in $STATE/LOGNAME.pid
start_runner() {
  local d="$1" log="$STATE/$2.log" mode="${3:-classic}"
  if [ "$mode" = "jit" ]; then
    as_inner "$d" bash -c 'export ACTIONS_RUNNER_INPUT_JITCONFIG="$(cat .jit)"; rm -f .jit; exec ./run.sh "$@"' _ "${@:4}" > "$log" 2>&1 &
  else
    as_inner "$d" ./run.sh "${@:4}" > "$log" 2>&1 &
  fi
  echo $! > "$STATE/$2.pid"
  say "START runner dir=$d mode=$mode pid=$(cat "$STATE/$2.pid")"
}

# wait_exit LOGNAME SECONDS -> waits until the runner process has ended
wait_exit() {
  local pid; pid=$(cat "$STATE/$1.pid"); local end=$(( $(date +%s) + $2 ))
  while kill -0 "$pid" 2>/dev/null; do
    [ "$(date +%s)" -ge "$end" ] && { say "WAIT $1 still runs after $2 s"; return 1; }
    sleep 2
  done
  say "WAIT $1 ended"
}

# wait_log LOGNAME PATTERN SECONDS -> waits until the log of the runner shows the pattern
wait_log() {
  local end=$(( $(date +%s) + $3 ))
  until grep -q -- "$2" "$STATE/$1.log" 2>/dev/null; do
    [ "$(date +%s)" -ge "$end" ] && { say "WAIT $1 no \"$2\" after $3 s"; return 1; }
    sleep 1
  done
}

show_log() { echo "----- log of runner $1"; sed 's/^/  | /' "$STATE/$1.log"; echo "-----"; }

stop_runner() {
  local pid; pid=$(cat "$STATE/$1.pid" 2>/dev/null) || return 0
  # run.sh -> run-helper.sh -> Runner.Listener : send the interrupt to the listener of this runner
  local l; l=$(pgrep -u "$INNER_USER" -f "runners/$1/bin/Runner.Listener" | head -1)
  [ -n "$l" ] && sudo kill -INT "$l" 2>/dev/null
  local end=$(( $(date +%s) + 30 ))
  while kill -0 "$pid" 2>/dev/null && [ "$(date +%s)" -lt "$end" ]; do sleep 1; done
  kill -0 "$pid" 2>/dev/null && kill_runner "$1"
  true
}

# ---- scale sets -------------------------------------------------------------

# build_ssctl SRC  builds the test program for scale sets. The module check sums are in go.sum.
build_ssctl() {
  ( cd "$1/investigation-28/ssctl" && GOTOOLCHAIN=auto GOFLAGS=-mod=readonly go build -o "$STATE/ssctl" . ) || { say "SSCTL build failed"; return 1; }
  say "SSCTL built go=$(cd "$1/investigation-28/ssctl" && GOTOOLCHAIN=auto go version | awk '{print $3}') client=$(awk '$1=="require" && $2 ~ /scaleset/ {print $3}' "$1/investigation-28/ssctl/go.mod")"
  cat > "$STATE/spawn.sh" <<SPAWN
#!/usr/bin/env bash
. "$1/investigation-28/lib.sh"
d=\$(new_runner_dir "\$1")
cat | put_secret_file "\$d" .jit
start_runner "\$d" "\$1" jit >/dev/null 2>&1 </dev/null
echo "started"
SPAWN
}

# ss TAG args...  runs the test program once in the foreground (for list and delete)
ss() {
  APP_KEY="$SSKEY" APP_CLIENT_ID="$APP_ID" APP_INSTALLATION_ID="$INSTALLATION_ID" "$STATE/ssctl" --url "https://github.com/$ORG" --group "$GROUP_NAME_PUBLIC" "$@"
}

# ss_start TAG args...  starts one scale set in the background. Log: $STATE/ss-TAG.log, control folder: $STATE/ctl-TAG
ss_start() {
  local tag="$1"; shift
  mkdir -p "$STATE/ctl-$tag"; rm -f "$STATE/ctl-$tag/stop"
  APP_KEY="$SSKEY" APP_CLIENT_ID="$APP_ID" APP_INSTALLATION_ID="$INSTALLATION_ID" "$STATE/ssctl" --url "https://github.com/$ORG" --group "$GROUP_NAME_PUBLIC" \
    --control "$STATE/ctl-$tag" --spawn "$STATE/spawn.sh" "$@" >> "$STATE/ss-$tag.log" 2>&1 &
  echo $! > "$STATE/ss-$tag.pid"
  say "SS start tag=$tag $*"
}
ss_ctl() { echo "$3" > "$STATE/ctl-$1/$2"; say "SS control tag=$1 $2=$3"; }
ss_stop() {
  local pid; pid=$(cat "$STATE/ss-$1.pid" 2>/dev/null) || return 0
  echo 1 > "$STATE/ctl-$1/stop"
  local end=$(( $(date +%s) + 75 ))
  while kill -0 "$pid" 2>/dev/null && [ "$(date +%s)" -lt "$end" ]; do sleep 1; done
  kill -0 "$pid" 2>/dev/null && { kill -INT "$pid"; sleep 5; }
  say "SS stopped tag=$1"
}
ss_count() { grep -c -- "$2" "$STATE/ss-$1.log" 2>/dev/null || true; }
# ss_wait TAG PATTERN COUNT SECONDS
ss_wait() {
  local end=$(( $(date +%s) + $4 ))
  until [ "$(ss_count "$1" "$2")" -ge "$3" ]; do
    [ "$(date +%s)" -ge "$end" ] && { say "WAIT ss-$1: no $3 x \"$2\" after $4 s"; return 1; }
    sleep 2
  done
}
ss_show() { echo "----- log of scale set $1"; sed 's/^/  | /' "$STATE/ss-$1.log"; echo "-----"; }
show_all_runner_logs() {
  local f
  for f in "$STATE"/${NAME_PREFIX}*.log; do
    [ -e "$f" ] || continue
    echo "----- log of runner $(basename "$f" .log)"; grep -E 'Listening|Running job|completed with result|Exiting|error|Error' "$f" | sed 's/^/  | /'
  done
}

# ---- a gate: a job on the gate runner waits until the host opens it ----------
# start_gate_runner RUN TEST  -> a kept classic runner with the label investigation-28-TEST-gate-RUN
start_gate_runner() {
  local d; d=$(new_runner_dir gate)
  sudo -u "$INNER_USER" mkdir -p "$INNER_HOME/gates"
  register_classic "$d" "${NAME_PREFIX}$2-gate-$1" "${NAME_PREFIX}$2-gate-$1" "$GROUP_NAME_PUBLIC" || return 1
  start_runner "$d" gate
}
open_gate() { sudo -u "$INNER_USER" touch "$INNER_HOME/gates/$1"; say "GATE $1 opened"; }

# jobs_state PATTERN -> "name=status/conclusion@runner ..." of the jobs of this run whose name matches. Needs GH_TOKEN.
jobs_state() {
  curl -sS -H "Authorization: Bearer $GH_TOKEN" -H "Accept: application/vnd.github+json" "$API/repos/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID/jobs?per_page=100" \
    | jq -r --arg p "$1" '[.jobs[] | select(.name|test($p)) | "\(.name)=\(.status)/\(.conclusion // "-")@\(.runner_name // "-")"] | sort | join(" ")'
}
# wait_jobs PATTERN COUNT SECONDS -> waits until COUNT jobs that match are completed
wait_jobs() {
  local end=$(( $(date +%s) + $3 )) n
  while :; do
    n=$(jobs_state "$1" | tr ' ' '\n' | grep -c '=completed/')
    [ "$n" -ge "$2" ] && return 0
    [ "$(date +%s)" -ge "$end" ] && { say "WAIT jobs \"$1\": only $n of $2 completed after $3 s"; return 1; }
    sleep 5
  done
}
