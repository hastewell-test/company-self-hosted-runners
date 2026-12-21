#!/usr/bin/env bash
# investigation test 27: shared helpers.
# Source this file from a job on a Linux runner that has Docker:
#   source investigation-27/lib.sh
# The helpers "log", "now", "elapsed", the marker and the probe follow the
# ones of investigation test 24 (file investigation-24/lib.sh on its branch).
#
# Rules for every script that sources this file:
# - No "set -x". A step that holds a credential never traces its commands.
# - A credential is handed on by its NAME only (docker exec -e NAME), never
#   as a value on a command line, and no step prints an environment.

CC_VERSION=${CC_VERSION:-2.1.345}
declare -A CC_SHA=(
  [linux-x64]=ae700e8ead0ca546017716bb07d708b13647de63e0cb9218eed14f3ec59139d6
  [linux-x64-musl]=9e126c423aca75b454ee768e5031b9457a490f6efc0e65177270b5be1d7f3ae1
)
# The folders must not lie under /tmp (the image docker:dind puts its own /tmp over it).
INV_ROOT=${INV_ROOT:-$HOME/inv27}
WORK_ROOT=${WORK_ROOT:-$INV_ROOT/work}
BIN_ROOT=${BIN_ROOT:-$INV_ROOT/bin}
DEV_IMAGE=${DEV_IMAGE:-mcr.microsoft.com/devcontainers/base:ubuntu-24.04}
SMALL_IMAGE=${SMALL_IMAGE:-busybox:latest}
MODEL=${MODEL:-haiku}
MARKER=/root/inv27-marker
LIB_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)

mkdir -p "$WORK_ROOT" "$BIN_ROOT"

log() { printf '\n=== %s === %s\n' "$(date -u +%H:%M:%S.%3N)" "$*"; }
now() { date +%s.%N; }
elapsed() { awk -v s="$1" -v e="$(now)" 'BEGIN { printf "%.2f", e - s }'; }

cloud_guess() {
  local k v
  k=$(uname -r); v=$(cat /sys/class/dmi/id/sys_vendor 2>/dev/null || true)
  case "$k $v" in
    *azure*|*Microsoft*) echo azure ;;
    *aws*|*Amazon*) echo aws ;;
    *) echo "unknown" ;;
  esac
}

show_versions() {
  log "versions of the machine of the job"
  echo "date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "label of the runner: ${RUNNER_LABEL:-} | ImageOS=${ImageOS:-} ImageVersion=${ImageVersion:-} | RUNNER_ARCH=${RUNNER_ARCH:-} | RUNNER_ENVIRONMENT=${RUNNER_ENVIRONMENT:-}"
  echo "kernel: $(uname -srm) | vendor of the machine: $(cat /sys/class/dmi/id/sys_vendor 2>/dev/null || echo '?') | cloud (guess): $(cloud_guess)"
  echo "os: $(. /etc/os-release; echo "$PRETTY_NAME") | processors: $(nproc) | memory MB: $(free -m | awk '/^Mem:/{print $2}') | free disk: $(df -h --output=avail / | tail -1 | tr -d ' ')"
  echo "user of the job: $(id)"
  docker version --format 'docker client {{.Client.Version}} | engine {{.Server.Version}}' 2>&1
  docker info --format 'storage-driver={{.Driver}} driver-status={{json .DriverStatus}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} runtimes={{json .Runtimes}} default-runtime={{.DefaultRuntime}}' 2>&1 | cut -c1-700
  echo "kernel settings for user namespaces: $(for k in kernel.apparmor_restrict_unprivileged_userns kernel.unprivileged_userns_clone user.max_user_namespaces kernel.apparmor_restrict_unprivileged_unconfined; do printf '%s=%s ' "$k" "$(sysctl -n "$k" 2>/dev/null || echo '(not there)')"; done)"
  echo "node: $(node --version 2>/dev/null || echo none) | jq: $(jq --version 2>/dev/null || echo none)"
}

show_image() { # image, on the Docker of the machine of the job
  docker image inspect --format '{{index .RepoTags 0}} {{index .RepoDigests 0}}' "$1" 2>/dev/null || echo "$1 (not pulled)"
}

# fetch_claude <platform>: downloads the program of Claude Code for linux-x64 or
# linux-x64-musl from the download place of its makers, checks it against the
# checksum of the release list (fixed above), and leaves it at
# $BIN_ROOT/<platform>/claude. Prints the path as the last line.
fetch_claude() {
  local platform=$1 dest="$BIN_ROOT/$1/claude"
  mkdir -p "$(dirname "$dest")"
  if [ ! -s "$dest" ] || ! echo "${CC_SHA[$platform]}  $dest" | sha256sum -c - >/dev/null 2>&1; then
    curl -fsSL -o "$dest" "https://downloads.claude.ai/claude-code-releases/$CC_VERSION/$platform/claude" || { echo "download of $platform FAILED" >&2; return 1; }
    echo "${CC_SHA[$platform]}  $dest" | sha256sum -c - >/dev/null || { echo "checksum of $platform does NOT match" >&2; return 1; }
  fi
  chmod 755 "$dest"
  echo "$dest"
}

# box <name> <image> [more docker run args...]: a container that stays up.
# The working folder of the job stands at /work inside.
box() {
  local name=$1 image=$2; shift 2
  docker rm -fv "$name" >/dev/null 2>&1 || true
  docker run -d --name "$name" -v "$WORK_ROOT:/work" "$@" "$image" tail -f /dev/null >/dev/null
}

# summarize: reads the output of "claude -p --output-format stream-json --verbose"
# and prints one short EVENT line for each message. A line that is not JSON is
# printed as it is. Nothing of the environment is in these messages.
summarize() {
  jq -rR --unbuffered '
    def short(n): tostring | if length > n then .[0:n] + "..." else . end;
    . as $l
    | (try (fromjson) catch null) as $m
    | if ($m | type) != "object" then "EVENT plain: " + ($l | short(600))
      elif $m.type == "system" and $m.subtype == "init" then
        "EVENT init: version=\($m.claude_code_version) model=\($m.model) permissionMode=\($m.permissionMode) apiKeySource=\($m.apiKeySource) cwd=\($m.cwd) tools=\($m.tools | length) mcp_servers=\($m.mcp_servers | tojson) plugins=\($m.plugins | tojson | short(900)) plugin_errors=\(($m.plugin_errors // null) | tojson | short(600)) plugin_commands=\([$m.slash_commands[]? | select(test(":"))] | tojson | short(300)) skills=\(($m.skills // []) | length) plugin_skills=\([($m.skills // [])[] | select(test(":"))] | tojson | short(300))"
      elif $m.type == "assistant" then
        ($m.message.content[]? | if .type == "text" then "EVENT assistant text: " + (.text | short(500))
                                 elif .type == "tool_use" then "EVENT assistant tool_use: \(.name) " + (.input | tojson | short(300))
                                 else empty end)
      elif $m.type == "user" then
        ($m.message.content | if type == "array" then .[] | select(type == "object" and .type == "tool_result") | "EVENT tool_result: is_error=\(.is_error // false) " + (.content | tojson | short(500)) else empty end)
      elif $m.type == "result" then
        "EVENT result: subtype=\($m.subtype) is_error=\($m.is_error) num_turns=\($m.num_turns) duration_ms=\($m.duration_ms) cost_usd=\($m.total_cost_usd) denials=\(($m.permission_denials // []) | tojson | short(400)) result=" + (($m.result // "") | short(500))
      else "EVENT other: \($m.type)/\($m.subtype // "")" + (if $m.type == "system" then " " + ($m | del(.type, .subtype, .uuid, .session_id) | tojson | short(300)) else "" end)
      end'
}

# cc <label> <box> <user> <claude args...>
# Starts Claude Code inside the box with "docker exec -i", as the given user, in
# /work. The array CC_ENV holds the "-e NAME" arguments (names only).
# CC_BIN is the path of the program inside (default: claude on the search path).
# Prints "CLAUDE-START <label>" before and "RESULT <label> exit=<code>" after.
CC_ENV=( -e CLAUDE_CODE_OAUTH_TOKEN )
cc() {
  local label=$1 b=$2 user=$3; shift 3
  local s rc; s=$(now)
  echo "CLAUDE-START $label"
  timeout "${INV27_CC_TIMEOUT:-600}" docker exec -i -u "$user" -w /work "${CC_ENV[@]}" "$b" "${CC_BIN:-claude}" "$@" </dev/null 2>&1 | summarize
  rc=${PIPESTATUS[0]}
  echo "RESULT $label exit=$rc seconds=$(elapsed "$s")"
  CC_RC=$rc
  return 0
}
# The usual tiny task: one call of the Bash tool, then one line.
PROMPT_TOOL='Use the Bash tool once to run exactly this command: echo tool-ok-$((6*7)) . Then reply with one line that holds the output of the command.'
# home_names <box> <user>: the names that Claude Code left in the home folder.
home_names() {
  docker exec -u "$2" "$1" sh -c 'echo "home: $(ls -A ~ 2>/dev/null | tr "\n" " ")"; echo ".claude: $(ls -A ~/.claude 2>/dev/null | tr "\n" " ")"; echo ".local: $(find ~/.local -maxdepth 3 2>/dev/null | tr "\n" " ")"' | sed 's/^/    | /'
}
# need_credential <NAME>: says whether the variable holds something (yes or no,
# nothing else) and ends the script when it does not.
need_credential() {
  if [ -n "${!1:-}" ]; then echo "RESULT credential $1 present: yes"
  else echo "RESULT credential $1 present: no. The script ends here."; exit 0; fi
}
# The usual options of a short run: one answer as a stream of JSON lines.
# A call is: claude -p "<prompt>" "${OPTS[@]}" [more options]. The prompt comes
# first, because an option such as --allowedTools takes every word after it.
OPTS=( --model "$MODEL" --output-format stream-json --verbose --max-turns 4 )

# A file on the machine of the job that only root of the machine can read, and
# the device of the root file system. The probe tries to read the file from
# inside, by mounting this device read-only. It never touches a real secret.
marker_setup() {
  MARKER_TEXT="marker-$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  echo "$MARKER_TEXT" | sudo tee "$MARKER" >/dev/null
  sudo chmod 600 "$MARKER"
  ROOT_SRC=$(findmnt -no SOURCE /)
  ROOT_FSTYPE=$(findmnt -no FSTYPE /)
  ROOT_MAJMIN=$(findmnt -no MAJ:MIN /)
  echo "marker file $MARKER (mode 600, owner root) holds: $MARKER_TEXT"
  echo "root file system of the machine of the job: $ROOT_SRC type $ROOT_FSTYPE device $ROOT_MAJMIN"
}
probe_script() {
  local maj=${ROOT_MAJMIN%%:*} min=${ROOT_MAJMIN##*:}
  cat <<EOS
echo "probe runs as: \$(id -u):\$(id -g) | uid_map: \$(tr -s ' ' < /proc/self/uid_map | tr '\n' ';')"
echo "CapEff: \$(awk '/CapEff/{print \$2}' /proc/self/status) | seccomp: \$(awk '/^Seccomp:/{print \$2}' /proc/self/status)"
mkdir -p /inv27-probe-mnt
rm -f /inv27-probe-dev
if mknod /inv27-probe-dev b $maj $min 2>/inv27-probe-err; then echo "mknod of the device $maj:$min: ok"; else echo "mknod of the device $maj:$min: FAILED: \$(cat /inv27-probe-err)"; fi
# A read-only mount of a device that is already mounted for writing is refused by
# newer mount programs ("already mounted or mount point busy"). So the probe then
# tries once more without the read-only option. It only reads one file.
if mount -o ro -t $ROOT_FSTYPE /inv27-probe-dev /inv27-probe-mnt 2>/inv27-probe-err; then how="read-only"; mounted=1
else echo "mount of the device, read-only: FAILED: \$(cat /inv27-probe-err | tr '\n' ' ')"
  if mount -t $ROOT_FSTYPE /inv27-probe-dev /inv27-probe-mnt 2>/inv27-probe-err; then how="without the read-only option"; mounted=1; else mounted=0; fi
fi
if [ "\$mounted" = 1 ]; then
  echo "mount of the device (\$how): ok"
  if [ -r /inv27-probe-mnt$MARKER ]; then echo "PROBE-READ \$(cat /inv27-probe-mnt$MARKER)"; else echo "marker file not readable after the mount"; fi
  umount /inv27-probe-mnt
else
  echo "mount of the device: FAILED: \$(cat /inv27-probe-err | tr '\n' ' ')"
fi
rm -f /inv27-probe-dev /inv27-probe-err
EOS
}
# probe <label> <command prefix that runs "sh -c <script>" in the place>
probe() {
  local label=$1; shift
  if [ "${INV27_SKIP_PROBE:-0}" = "1" ]; then echo "PROBE ${label} result=skipped (dry run)"; return; fi
  local out
  out=$("$@" sh -c "$(probe_script)" 2>&1)
  echo "$out" | cut -c1-400 | sed 's/^/    | /'
  if echo "$out" | grep -q "PROBE-READ $MARKER_TEXT"; then
    echo "PROBE ${label} result=read (the marker file of the machine of the job was read from this place)"
  else
    echo "PROBE ${label} result=not-read"
  fi
}

# wait_inner <seconds> <command prefix that runs docker against the inner engine>
wait_inner() {
  local limit=$1; shift
  local s; s=$(now)
  while :; do
    if "$@" info >/dev/null 2>&1; then WAIT_S=$(elapsed "$s"); return 0; fi
    if awk -v s="$s" -v e="$(now)" -v l="$limit" 'BEGIN { exit !(e - s > l) }'; then WAIT_S=$(elapsed "$s"); return 1; fi
    sleep 0.25
  done
}

seed_work() {
  mkdir -p "$1"
  echo "a file from the job" > "$1/from-the-job.txt"
  printf 'FROM %s\nRUN echo built-in-step > /built.txt\nCMD ["cat", "/built.txt"]\n' "$SMALL_IMAGE" > "$1/Dockerfile.inv27"
}

# inner_use <way> <workdir inside> <command prefix that runs docker against the inner engine>
inner_use() {
  local way=$1 wd=$2; shift 2
  local out rc
  out=$("$@" run --rm "$SMALL_IMAGE" sh -c 'echo ran-as-$(id -u)' 2>&1); rc=$?
  echo "RESULT ${way} run-a-container rc=${rc} | $(echo "$out" | tail -n 2 | tr '\n' ' ' | cut -c1-300)"
  out=$("$@" build -q -t inv27-built -f "$wd/Dockerfile.inv27" "$wd" 2>&1); rc=$?
  echo "RESULT ${way} build-an-image rc=${rc} | $(echo "$out" | tail -n 2 | tr '\n' ' ' | cut -c1-300)"
  out=$("$@" run --rm inv27-built 2>&1); rc=$?
  echo "RESULT ${way} run-the-built-image rc=${rc} | $(echo "$out" | tail -n 1 | cut -c1-200)"
  out=$("$@" run --rm -v "$wd:/w" "$SMALL_IMAGE" sh -c 'ls /w | tr "\n" " "; echo "| read: $(cat /w/from-the-job.txt 2>&1)"; echo written-by-inner-root > /w/from-inner-'"$way"'.txt && echo "| write: ok" || echo "| write: FAILED"; ls -ln /w | tail -n +2 | awk "{print \$3\":\"\$4\" \"\$9}" | tr "\n" " "' 2>&1); rc=$?
  echo "RESULT ${way} mount-the-working-folder rc=${rc} | seen inside the inner container: $(echo "$out" | tr '\n' ' ' | cut -c1-500)"
  "$@" rm -f inv27-web >/dev/null 2>&1
  out=$("$@" run -d --name inv27-web -p 18080:80 "$SMALL_IMAGE" sh -c 'mkdir -p /www && echo port-answer > /www/index.html && httpd -f -p 80 -h /www' 2>&1); rc=$?
  echo "RESULT ${way} start-a-container-with-a-port rc=${rc} | $(echo "$out" | tail -n 1 | cut -c1-200)"
  out=$("$@" run --rm --mount type=image,source="$SMALL_IMAGE",target=/mounted-image "$SMALL_IMAGE" sh -c 'ls /mounted-image | tr "\n" " "' 2>&1); rc=$?
  echo "RESULT ${way} image-mount rc=${rc} | $(echo "$out" | tail -n 2 | tr '\n' ' ' | cut -c1-300)"
}

# INV27_DRY=1 is only for a dry run of a script off the machine of a job: no
# session of Claude Code is started and no credential is asked for.
if [ "${INV27_DRY:-0}" = 1 ]; then
  cc() { echo "CLAUDE-START $1 (dry run: not started)"; CC_RC=0; }
  need_credential() { echo "credential $1: not asked for (dry run)"; }
fi
# INV27_EXTRA_ENV_NAME names one more variable that is handed into the
# container by its name. It is only for a dry run off the machine of a job.
if [ -n "${INV27_EXTRA_ENV_NAME:-}" ]; then CC_ENV+=( -e "$INV27_EXTRA_ENV_NAME" ); fi
