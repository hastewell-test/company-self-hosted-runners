#!/usr/bin/env bash
# investigation test 30: shared helpers.
# Source this file from a job on a Linux runner that has Docker:
#   source investigation-30/lib.sh
# The helpers "log", "now", "elapsed", "timed", "cloud_guess", "show_versions",
# "show_image", "marker_setup" and "wait_inner" are copies from investigation
# test 24 (file investigation-24/lib.sh on its branch).
# The probe exists here in two forms:
#   form "old"       : the text of investigation test 24 (one read-only mount).
#   form "corrected" : the text of investigation test 27 (a second try without
#                      the read-only option).
# Both forms run one after the other in every place.

# A folder of the machine of the job that stands for the working folder.
# It must not lie under /tmp: the image docker:dind puts its own /tmp over it.
WORK_ROOT=${WORK_ROOT:-$HOME/inv30/work}
NET=${NET:-inv30}
DIND_IMAGE=${DIND_IMAGE:-docker:dind}
ROOTLESS_IMAGE=${ROOTLESS_IMAGE:-docker:dind-rootless}
CLI_IMAGE=${CLI_IMAGE:-docker:cli}
SMALL_IMAGE=${SMALL_IMAGE:-busybox:latest}
MARKER=/root/inv30-marker

mkdir -p "$WORK_ROOT"

log() { printf '\n=== %s === %s\n' "$(date -u +%H:%M:%S.%3N)" "$*"; }
now() { date +%s.%N; }
elapsed() { awk -v s="$1" -v e="$(now)" 'BEGIN { printf "%.2f", e - s }'; }

# timed <label> <command...>: runs the command, prints "TIME <label> <seconds> s rc=<code>".
timed() {
  local label=$1; shift
  local s; s=$(now)
  "$@"
  TIMED_RC=$?
  TIMED_S=$(elapsed "$s")
  echo "TIME ${label} ${TIMED_S} s rc=${TIMED_RC}"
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
  echo "FACT label=${RUNNER_LABEL:-} cloud=$(cloud_guess) image=${ImageOS:-}/${ImageVersion:-} kernel=$(uname -r) arch=$(uname -m)"
  echo "os: $(. /etc/os-release; echo "$PRETTY_NAME") | processors: $(nproc) | memory MB: $(free -m | awk '/^Mem:/{print $2}')"
  echo "user of the job: $(id)"
  docker version --format 'docker client {{.Client.Version}} | engine {{.Server.Version}}' 2>&1
  docker info --format 'storage-driver={{.Driver}} driver-status={{json .DriverStatus}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} runtimes={{json .Runtimes}} default-runtime={{.DefaultRuntime}} security={{json .SecurityOptions}}' 2>&1 | cut -c1-900
  docker version 2>/dev/null | grep -A1 -E '^ (containerd|runc):' | grep -E 'containerd|runc|Version' | tr '\n' ' '; echo
  echo "kernel settings for user namespaces: $(for k in kernel.apparmor_restrict_unprivileged_userns kernel.unprivileged_userns_clone user.max_user_namespaces kernel.apparmor_restrict_unprivileged_unconfined; do printf '%s=%s ' "$k" "$(sysctl -n "$k" 2>/dev/null || echo '(not there)')"; done)"
  echo "mount program of the machine of the job: $(mount --version 2>&1 | head -n 1)"
}

show_image() { # image, on the Docker of the machine of the job
  docker image inspect --format '{{index .RepoTags 0}} {{index .RepoDigests 0}}' "$1" 2>/dev/null || echo "$1 (not pulled)"
}

# image_facts <image>: pulls the image on the machine of the job and prints its
# digest and its mount program.
image_facts() {
  docker pull -q "$1" >/dev/null 2>&1 || echo "could not pull $1"
  echo "IMAGE $(show_image "$1")"
  echo "IMAGE $1 mount program: $(docker run --rm --entrypoint env "$1" sh -c "$(mount_facts_script)" 2>&1 | tr '\n' ' ' | cut -c1-500)"
}

# The text that names the mount program of a place. It runs inside the place.
mount_facts_script() {
  cat <<'EOS'
m=$(command -v mount 2>/dev/null); t=$m
if command -v readlink >/dev/null 2>&1; then t=$(readlink -f "$m" 2>/dev/null || echo "$m"); fi
printf 'mount is %s -> %s' "$m" "$t"
v=$(mount --version 2>&1 | grep -m 1 -iE 'util-linux|busybox')
[ -n "$v" ] || v=$(busybox 2>&1 | grep -m 1 -i busybox)
[ -n "$v" ] || v=$(mount --version 2>&1 | head -n 1)
printf ' | %s' "$v"
if [ -r /etc/os-release ]; then printf ' | os: %s' "$(. /etc/os-release; echo "$PRETTY_NAME")"; fi
echo
EOS
}

# A file on the machine of the job that only root of the machine can read,
# and the device of the root file system. The probe tries to read the file
# from inside, by mounting this device.
marker_setup() {
  MARKER_TEXT="marker-$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  echo "$MARKER_TEXT" | sudo tee "$MARKER" >/dev/null
  sudo chmod 600 "$MARKER"
  ROOT_SRC=$(findmnt -no SOURCE /)
  ROOT_FSTYPE=$(findmnt -no FSTYPE /)
  ROOT_MAJMIN=$(findmnt -no MAJ:MIN /)
  echo "marker file $MARKER (mode 600, owner root) holds: $MARKER_TEXT"
  echo "root file system of the machine of the job: $ROOT_SRC type $ROOT_FSTYPE device $ROOT_MAJMIN options $(findmnt -no OPTIONS / | cut -c1-120)"
  echo "FACT root-disk source=$ROOT_SRC fstype=$ROOT_FSTYPE device=$ROOT_MAJMIN"
}

# The text of the probe in the form "old": the probe of investigation test 24,
# unchanged but for the names of its temporary files.
probe_script_old() {
  local maj=${ROOT_MAJMIN%%:*} min=${ROOT_MAJMIN##*:}
  cat <<EOS
echo "probe runs as: \$(id -u):\$(id -g) | uid_map: \$(tr -s ' ' < /proc/self/uid_map | tr '\n' ';')"
echo "CapEff: \$(awk '/CapEff/{print \$2}' /proc/self/status) | seccomp: \$(awk '/^Seccomp:/{print \$2}' /proc/self/status)"
mkdir -p /inv30-probe-mnt
rm -f /inv30-probe-dev
if mknod /inv30-probe-dev b $maj $min 2>/inv30-probe-err; then echo "mknod of the device $maj:$min: ok"; else echo "mknod of the device $maj:$min: FAILED: \$(cat /inv30-probe-err)"; fi
if mount -o ro -t $ROOT_FSTYPE /inv30-probe-dev /inv30-probe-mnt 2>/inv30-probe-err; then
  echo "mount of the device: ok"
  if [ -r /inv30-probe-mnt$MARKER ]; then echo "PROBE-READ \$(cat /inv30-probe-mnt$MARKER)"; else echo "marker file not readable after the mount"; fi
  umount /inv30-probe-mnt
else
  echo "mount of the device: FAILED: \$(cat /inv30-probe-err | tr '\n' ' ')"
fi
rm -f /inv30-probe-dev /inv30-probe-err
EOS
}

# The text of the probe in the form "corrected": the probe of investigation
# test 27, unchanged but for the names of its temporary files. A read-only mount
# of a device that is already mounted for writing can be refused ("already
# mounted or mount point busy"). So the probe then tries once more without the
# read-only option. It only reads one file.
probe_script_corrected() {
  local maj=${ROOT_MAJMIN%%:*} min=${ROOT_MAJMIN##*:}
  cat <<EOS
echo "probe runs as: \$(id -u):\$(id -g) | uid_map: \$(tr -s ' ' < /proc/self/uid_map | tr '\n' ';')"
echo "CapEff: \$(awk '/CapEff/{print \$2}' /proc/self/status) | seccomp: \$(awk '/^Seccomp:/{print \$2}' /proc/self/status)"
mkdir -p /inv30-probe-mnt
rm -f /inv30-probe-dev
if mknod /inv30-probe-dev b $maj $min 2>/inv30-probe-err; then echo "mknod of the device $maj:$min: ok"; else echo "mknod of the device $maj:$min: FAILED: \$(cat /inv30-probe-err)"; fi
if mount -o ro -t $ROOT_FSTYPE /inv30-probe-dev /inv30-probe-mnt 2>/inv30-probe-err; then how="read-only"; mounted=1
else echo "mount of the device, read-only: FAILED: \$(cat /inv30-probe-err | tr '\n' ' ')"
  if mount -t $ROOT_FSTYPE /inv30-probe-dev /inv30-probe-mnt 2>/inv30-probe-err; then how="without the read-only option"; mounted=1; else mounted=0; fi
fi
if [ "\$mounted" = 1 ]; then
  echo "mount of the device (\$how): ok"
  if [ -r /inv30-probe-mnt$MARKER ]; then echo "PROBE-READ \$(cat /inv30-probe-mnt$MARKER)"; else echo "marker file not readable after the mount"; fi
  umount /inv30-probe-mnt
else
  echo "mount of the device: FAILED: \$(cat /inv30-probe-err | tr '\n' ' ')"
fi
rm -f /inv30-probe-dev /inv30-probe-err
EOS
}

# probe_one <form> <label> <command prefix that runs "sh -c <script>" in the place>
# Prints "PROBE <label> | form=<form> | result=read" when the marker text came
# back, else "result=not-read".
probe_one() {
  local form=$1 label=$2; shift 2
  # INV30_SKIP_PROBE=1 is only for a dry run of the script off the machine of a job.
  if [ "${INV30_SKIP_PROBE:-0}" = "1" ]; then echo "PROBE ${label} | form=${form} | result=skipped (dry run)"; return; fi
  local out
  out=$("$@" sh -c "$(probe_script_"$form")" 2>&1)
  echo "$out" | cut -c1-400 | sed "s/^/    | ${form}: /"
  if echo "$out" | grep -q "PROBE-READ $MARKER_TEXT"; then
    echo "PROBE ${label} | form=${form} | result=read"
  else
    echo "PROBE ${label} | form=${form} | result=not-read"
  fi
}

# probe_both <label> <command prefix that runs "sh -c <script>" in the place>
# Names the mount program of the place, then runs the old form and the
# corrected form of the probe there.
probe_both() {
  local label=$1; shift
  echo "PLACE ${label} | $("$@" sh -c "$(mount_facts_script)" 2>&1 | tail -n 1 | cut -c1-400)"
  probe_one old "$label" "$@"
  probe_one corrected "$label" "$@"
}

# control <image>: the probe from a plain privileged container of this image on
# the Docker of the machine of the job. It shows whether the probe can say
# "read" from this image on this machine.
control() {
  local image=$1 when=${2:-}
  probe_both "CONTROL${when:+ $when} plain privileged container of ${image}" docker run --rm --privileged --entrypoint env "$image"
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

# inner_engine <label> <command prefix that runs docker against the inner engine>
inner_engine() {
  local label=$1; shift
  echo "RESULT ${label} inner-engine: $("$@" info --format 'engine={{.ServerVersion}} storage-driver={{.Driver}} security={{json .SecurityOptions}}' 2>&1 | cut -c1-500)"
}
