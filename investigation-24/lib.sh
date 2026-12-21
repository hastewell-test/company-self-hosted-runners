#!/usr/bin/env bash
# investigation test 24: shared helpers.
# Source this file from a job on a Linux runner that has Docker:
#   source investigation-24/lib.sh
# The helpers "log", "now", "elapsed" and "timed" follow the ones of
# investigation test 21 (file investigation-21/lib.sh on its branch).

# A folder of the machine of the job that stands for the working folder.
# It must not lie under /tmp: the image docker:dind puts its own /tmp over it.
WORK_ROOT=${WORK_ROOT:-$HOME/inv24/work}
STATE_ROOT=${STATE_ROOT:-$HOME/inv24/state}
NET=${NET:-inv24}
DIND_IMAGE=${DIND_IMAGE:-docker:dind}
ROOTLESS_IMAGE=${ROOTLESS_IMAGE:-docker:dind-rootless}
DEV_IMAGE=${DEV_IMAGE:-mcr.microsoft.com/devcontainers/base:ubuntu-24.04}
REGISTRY_IMAGE=${REGISTRY_IMAGE:-registry:3}
USUAL_IMAGE=${USUAL_IMAGE:-postgres:17}
SMALL_IMAGE=${SMALL_IMAGE:-busybox:latest}
MIRROR_NAME=${MIRROR_NAME:-inv24-mirror}
MARKER=/root/inv24-marker

mkdir -p "$WORK_ROOT" "$STATE_ROOT"

log() { printf '\n=== %s === %s\n' "$(date -u +%H:%M:%S.%3N)" "$*"; }
now() { date +%s.%N; }
elapsed() { awk -v s="$1" -v e="$(now)" 'BEGIN { printf "%.2f", e - s }'; }

# timed <label> <command...>: runs the command, prints "TIME <label> <seconds> s rc=<code>".
# The return code is kept in TIMED_RC, the seconds in TIMED_S. Never fails.
timed() {
  local label=$1; shift
  local s; s=$(now)
  "$@"
  TIMED_RC=$?
  TIMED_S=$(elapsed "$s")
  echo "TIME ${label} ${TIMED_S} s rc=${TIMED_RC}"
  return 0
}

# try <label> <command...>: runs the command, prints its last lines and "TRY <label> rc=<code>".
try() {
  local label=$1; shift
  local out rc
  out=$("$@" 2>&1); rc=$?
  echo "$out" | tail -n "${TRY_LINES:-6}" | cut -c1-400 | sed 's/^/    | /'
  echo "TRY ${label} rc=${rc}"
  TRY_RC=$rc
  return 0
}

# The cloud of the machine of the job, guessed from the kernel and the vendor of the machine.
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
  docker info --format 'storage-driver={{.Driver}} driver-status={{json .DriverStatus}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} runtimes={{json .Runtimes}} default-runtime={{.DefaultRuntime}} security={{json .SecurityOptions}}' 2>&1 | cut -c1-900
  docker version 2>/dev/null | grep -A1 -E '^ (containerd|runc):' | grep -E 'containerd|runc|Version' | tr '\n' ' '; echo
  echo "kernel settings for user namespaces: $(for k in kernel.apparmor_restrict_unprivileged_userns kernel.unprivileged_userns_clone user.max_user_namespaces kernel.apparmor_restrict_unprivileged_unconfined; do printf '%s=%s ' "$k" "$(sysctl -n "$k" 2>/dev/null || echo '(not there)')"; done)"
  if [ -f /etc/docker/daemon.json ]; then echo "/etc/docker/daemon.json: $(tr -d '\n' < /etc/docker/daemon.json | cut -c1-600)"; else echo "no /etc/docker/daemon.json"; fi
}

show_image() { # image, on the Docker of the machine of the job
  docker image inspect --format '{{index .RepoTags 0}} {{index .RepoDigests 0}}' "$1" 2>/dev/null || echo "$1 (not pulled)"
}

# A file on the machine of the job that only root of the machine can read,
# and the device of the root file system. The probe tries to read the file
# from inside, by mounting this device read-only.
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

# The text of the probe. It runs as a shell script in a place inside.
# It prints "PROBE-READ <text>" when it could read the marker file.
probe_script() {
  local maj=${ROOT_MAJMIN%%:*} min=${ROOT_MAJMIN##*:}
  cat <<EOS
echo "probe runs as: \$(id -u):\$(id -g) | uid_map: \$(tr -s ' ' < /proc/self/uid_map | tr '\n' ';')"
echo "CapEff: \$(awk '/CapEff/{print \$2}' /proc/self/status) | seccomp: \$(awk '/^Seccomp:/{print \$2}' /proc/self/status)"
mkdir -p /inv24-probe-mnt
rm -f /inv24-probe-dev
if mknod /inv24-probe-dev b $maj $min 2>/inv24-probe-err; then echo "mknod of the device $maj:$min: ok"; else echo "mknod of the device $maj:$min: FAILED: \$(cat /inv24-probe-err)"; fi
if mount -o ro -t $ROOT_FSTYPE /inv24-probe-dev /inv24-probe-mnt 2>/inv24-probe-err; then
  echo "mount of the device: ok"
  if [ -r /inv24-probe-mnt$MARKER ]; then echo "PROBE-READ \$(cat /inv24-probe-mnt$MARKER)"; else echo "marker file not readable after the mount"; fi
  umount /inv24-probe-mnt
else
  echo "mount of the device: FAILED: \$(cat /inv24-probe-err | tr '\n' ' ')"
fi
rm -f /inv24-probe-dev /inv24-probe-err
EOS
}

# probe <label> <command prefix that runs "sh -c <script>" in the place>
# Prints "PROBE <label> result=read" when the marker text came back, else "result=not-read".
probe() {
  local label=$1; shift
  # On the machine of the job the probe runs for real. INV24_SKIP_PROBE=1 is only
  # for a dry run of the script off the job's machine; it skips the mount attempt.
  if [ "${INV24_SKIP_PROBE:-0}" = "1" ]; then echo "PROBE ${label} result=skipped (dry run)"; return; fi
  local out
  out=$("$@" sh -c "$(probe_script)" 2>&1)
  echo "$out" | cut -c1-400 | sed 's/^/    | /'
  if echo "$out" | grep -q "PROBE-READ $MARKER_TEXT"; then
    echo "PROBE ${label} result=read (the marker file of the machine of the job was read from this place)"
  else
    echo "PROBE ${label} result=not-read"
  fi
}

# A pull through cache for Docker Hub on the network $NET, with the name $MIRROR_NAME.
mirror_start() {
  docker network inspect "$NET" >/dev/null 2>&1 || docker network create "$NET" >/dev/null
  docker rm -fv "$MIRROR_NAME" >/dev/null 2>&1 || true
  docker run -d --name "$MIRROR_NAME" --network "$NET" -e OTEL_TRACES_EXPORTER=none \
    -e REGISTRY_PROXY_REMOTEURL=https://registry-1.docker.io "$REGISTRY_IMAGE" >/dev/null
  MIRROR_IP=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$NET\").IPAddress}}" "$MIRROR_NAME")
  local i
  for i in $(seq 1 40); do
    docker run --rm --network "$NET" "$SMALL_IMAGE" wget -q -O /dev/null "http://$MIRROR_NAME:5000/v2/" 2>/dev/null && break
    sleep 0.5
  done
  echo "mirror: $(show_image "$REGISTRY_IMAGE") at http://$MIRROR_NAME:5000 (address $MIRROR_IP)"
}
mirror_empty() {
  docker rm -fv "$MIRROR_NAME" >/dev/null 2>&1 || true
  mirror_start >/dev/null
}

# wait_inner <seconds> <command prefix that runs docker against the inner engine>
# Waits until "docker info" answers. Sets WAIT_S and returns 0, or returns 1.
wait_inner() {
  local limit=$1; shift
  local s; s=$(now)
  while :; do
    if "$@" info >/dev/null 2>&1; then WAIT_S=$(elapsed "$s"); return 0; fi
    if awk -v s="$s" -v e="$(now)" -v l="$limit" 'BEGIN { exit !(e - s > l) }'; then WAIT_S=$(elapsed "$s"); return 1; fi
    sleep 0.25
  done
}

# inner_facts <way> <command prefix that runs docker against the inner engine>
inner_facts() {
  local way=$1; shift
  echo "RESULT ${way} inner-engine: $("$@" info --format 'engine={{.ServerVersion}} storage-driver={{.Driver}} driver-status={{json .DriverStatus}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} security={{json .SecurityOptions}} root-dir={{.DockerRootDir}}' 2>&1 | cut -c1-700)"
}

# seed_work <folder on the machine of the job>: writes the files that inner_use
# reads and builds from. Call it before inner_use, on the folder that is mounted
# into the place at <workdir inside>.
seed_work() {
  mkdir -p "$1"
  echo "a file from the job" > "$1/from-the-job.txt"
  printf 'FROM %s\nRUN echo built-in-step > /built.txt\nCMD ["cat", "/built.txt"]\n' "$SMALL_IMAGE" > "$1/Dockerfile.inv24"
}

# inner_use <way> <workdir inside> <command prefix that runs docker against the inner engine>
# The use that the rows ask for: run a container, build an image (from the mounted
# working folder as the context, so no stdin is needed), mount the working folder,
# reach a published port, mount an image.
# The command prefix must run where <workdir inside> exists at this path (the place
# of Claude), and that folder must have been prepared with seed_work.
inner_use() {
  local way=$1 wd=$2; shift 2
  local out rc
  out=$("$@" run --rm "$SMALL_IMAGE" sh -c 'echo ran-as-$(id -u)' 2>&1); rc=$?
  echo "RESULT ${way} run-a-container rc=${rc} | $(echo "$out" | tail -n 2 | tr '\n' ' ' | cut -c1-300)"
  out=$("$@" build -q -t inv24-built -f "$wd/Dockerfile.inv24" "$wd" 2>&1); rc=$?
  echo "RESULT ${way} build-an-image rc=${rc} | $(echo "$out" | tail -n 2 | tr '\n' ' ' | cut -c1-300)"
  out=$("$@" run --rm inv24-built 2>&1); rc=$?
  echo "RESULT ${way} run-the-built-image rc=${rc} | $(echo "$out" | tail -n 1 | cut -c1-200)"
  out=$("$@" run --rm -v "$wd:/w" "$SMALL_IMAGE" sh -c 'ls /w | tr "\n" " "; echo "| read: $(cat /w/from-the-job.txt 2>&1)"; echo written-by-inner-root > /w/from-inner-'"$way"'.txt && echo "| write: ok" || echo "| write: FAILED"; ls -ln /w | tail -n +2 | awk "{print \$3\":\"\$4\" \"\$9}" | tr "\n" " "' 2>&1); rc=$?
  echo "RESULT ${way} mount-the-working-folder rc=${rc} | seen inside the inner container: $(echo "$out" | tr '\n' ' ' | cut -c1-500)"
  "$@" rm -f inv24-web >/dev/null 2>&1
  out=$("$@" run -d --name inv24-web -p 18080:80 "$SMALL_IMAGE" sh -c 'mkdir -p /www && echo port-answer > /www/index.html && httpd -f -p 80 -h /www' 2>&1); rc=$?
  echo "RESULT ${way} start-a-container-with-a-port rc=${rc} | $(echo "$out" | tail -n 1 | cut -c1-200)"
  out=$("$@" run --rm --mount type=image,source="$SMALL_IMAGE",target=/mounted-image "$SMALL_IMAGE" sh -c 'ls /mounted-image | tr "\n" " "' 2>&1); rc=$?
  echo "RESULT ${way} image-mount rc=${rc} | $(echo "$out" | tail -n 2 | tr '\n' ' ' | cut -c1-300)"
}

# pull_times <way> <command prefix that runs docker against the inner engine>
# The time of a pull of the usual image, directly from Docker Hub.
pull_time() {
  local way=$1 pass=$2; shift 2
  "$@" image rm -f "$USUAL_IMAGE" >/dev/null 2>&1
  timed "${way} pull ${USUAL_IMAGE} pass=${pass}" "$@" pull -q "$USUAL_IMAGE"
}

owners() { # folder on the machine of the job
  ( cd "$1" && sudo find . -mindepth 1 -maxdepth 2 -printf '%u(%U):%g(%G) %m %p\n' | sort -k3 )
}
