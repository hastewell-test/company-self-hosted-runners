# planning test 18: shared helpers. Read with ". lib.sh" from run.sh. A copy of the helpers of planning test 08 (planning-08/lib.sh on its branch), changed in the two names of the piece and in one place: machine() takes more arguments for "docker create" from the variable MARGS.
# Written for a plain POSIX shell (dash on a runner of GitHub, the shell of
# BusyBox in a container with the Docker client), so no arrays and no bashisms.
#
# The words:
#   level 0    the Docker that the test starts on (of the runner, or of the computer).
#   a machine  one container of the image docker:dind-rootless: a Docker Engine
#              that runs without root rights inside a container.
#   X          a command prefix that runs the Docker client against one level.
#              X0 is "docker". The prefix of a machine goes through "docker exec"
#              of the level below, so the prefixes nest.
# The probe is the corrected probe of investigation test 30 (file
# investigation-30/lib.sh on its branch), changed only in the names of its files.

P=${P:-p18}
LABELS="--label hastewell.project=runner-system-and-sandboxed-claude --label hastewell.piece=18-arrangements-inside-the-wall"
ROOTLESS=${ROOTLESS:-docker:dind-rootless}
BUSY=${BUSY:-busybox:latest}
SOCK=unix:///run/user/1000/docker.sock
SMALL="--security-opt seccomp=unconfined --security-opt apparmor=unconfined --security-opt systempaths=unconfined --device /dev/net/tun"
TMPD=${TMPD:-/tmp/$P-tmp}
X0=${X0:-docker}
# The largest range of subordinate user numbers that level 1 takes when the
# ranges are prepared. Each level below needs 100000 numbers less.
RANGE1=${RANGE1:-465536}
MARKER=/root/$P-marker
mkdir -p "$TMPD/etc"

say() { printf '\n=== %s === %s\n' "$(date -u +%H:%M:%S)" "$*"; }
now() { date +%s.%N 2>/dev/null | grep -v N || date +%s; }
since() { awk -v s="$1" -v e="$(now)" 'BEGIN { printf "%.1f", e - s }'; }
one() { tr '\n' ' ' | tr -s ' ' | cut -c1-"${1:-300}"; }

# give IMAGE "XFROM" "XTO": hands an image from one level to another without a download.
give() { $2 save "$1" | $3 load >/dev/null 2>&1 || echo "NOTE could not hand $1 to the next level"; }

# sizeof "X": how many user numbers a container of this level holds.
sizeof() { $1 run --rm $LABELS $BUSY awk '{ s += $3 } END { print s }' /proc/self/uid_map 2>/dev/null; }

# machine "XPREV" NAME GRANTS RANGES WORK [extra]
#   GRANTS  privileged | small
#   RANGES  default (the image as it is) | prepared (subordinate ranges that fit the level below)
#   WORK    what the level below mounts as /work and /work-open: a folder or volume
#           prefix at level 0 ("<x>" and "<x>-open"), or "/work" inside a machine.
#   extra   "gvisor": the files of $GVDIR are put into the machine before its start.
# Sets MX, the prefix of the Docker of the new machine. Returns 0 when it is ready.
machine() {
  mxp=$1; mname=$2; mgr=$3; mrg=$4; mwork=$5; mextra=${6:-}
  case $mgr in privileged) GR=--privileged ;; small) GR=$SMALL ;; esac
  case $mwork in /work) mw1=/work; mw2=/work-open ;; *) mw1=$mwork; mw2=$mwork-open ;; esac
  $mxp rm -f -v "$mname" >/dev/null 2>&1
  MX="$mxp exec -i -e DOCKER_HOST=$SOCK $mname docker"
  cmd="dockerd --host=$SOCK"
  [ "$mextra" = gvisor ] && cmd="$cmd --config-file=/etc/$P/daemon.json"
  [ -n "${MBIP:-}" ] && cmd="$cmd --bip=$MBIP"
  ms=$(now)
  if ! out=$($mxp create --name "$mname" $LABELS $GR ${MARGS:-} -e DOCKER_TLS_CERTDIR= -v "$mw1:/work" -v "$mw2:/work-open" $ROOTLESS $cmd 2>&1); then
    echo "RESULT machine=$mname grants=$mgr ranges=$mrg ready=no step=create error=[$(echo "$out" | one 400)]"; return 1
  fi
  size=$(sizeof "$mxp")
  if [ "$mrg" = prepared ]; then
    count=$(awk -v s="$size" -v m="$RANGE1" 'BEGIN { c = s - 100000; if (c > m) c = m; printf "%d", c }')
    if [ "$count" -lt 1 ]; then
      echo "RESULT machine=$mname grants=$mgr ranges=$mrg ready=no step=ranges error=[the level below holds only $size user numbers, no range above 100000 fits]"; $mxp rm -f -v "$mname" >/dev/null 2>&1; return 1
    fi
    echo "rootless:100000:$count" > "$TMPD/etc/subuid"; cp "$TMPD/etc/subuid" "$TMPD/etc/subgid"
    if ! out=$(tar -C "$TMPD" -cf - etc/subuid etc/subgid | $mxp cp - "$mname:/" 2>&1); then
      echo "RESULT machine=$mname grants=$mgr ranges=$mrg ready=no step=copy-ranges error=[$(echo "$out" | one 300)]"; $mxp rm -f -v "$mname" >/dev/null 2>&1; return 1
    fi
  fi
  if [ "$mextra" = gvisor ]; then
    if ! out=$(tar -C "$GVDIR" -cf - . | $mxp cp - "$mname:/" 2>&1); then
      echo "RESULT machine=$mname step=copy-gvisor error=[$(echo "$out" | one 300)]"
    fi
  fi
  out=$($mxp start "$mname" 2>&1) || { echo "RESULT machine=$mname grants=$mgr ranges=$mrg ready=no step=start error=[$(echo "$out" | one 400)]"; $mxp rm -f -v "$mname" >/dev/null 2>&1; return 1; }
  i=0; ready=no
  while [ $i -lt 240 ]; do
    if $MX info >/dev/null 2>&1; then ready=yes; break; fi
    [ "$($mxp inspect -f '{{.State.Running}}' "$mname" 2>/dev/null)" = true ] || break
    sleep 0.5; i=$((i + 1))
  done
  if [ $ready != yes ]; then
    echo "RESULT machine=$mname grants=$mgr ranges=$mrg ready=no step=daemon level-below-holds=$size state=[$($mxp inspect -f '{{.State.Status}} exit={{.State.ExitCode}}' "$mname" 2>&1 | one 60)] error=[$($mxp logs "$mname" 2>&1 | grep -iE 'error|denied|not permitted|permission|invalid|fail|cannot|no such' | grep -viE 'modprobe|lsmod|Device "' | tail -n 4 | one 700)]"
    $mxp rm -f -v "$mname" >/dev/null 2>&1; return 1
  fi
  echo "RESULT machine=$mname grants=$mgr ranges=$mrg ready=yes seconds=$(since "$ms") level-below-holds=$size subuid=[$($mxp exec "$mname" cat /etc/subuid 2>&1 | grep rootless | one 60)] $($MX info --format 'engine={{.ServerVersion}} storage={{.Driver}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} security={{json .SecurityOptions}}' 2>&1 | one 300)"
  echo "FACT machine=$mname top-level: user=[$($mxp exec "$mname" id 2>&1 | one 80)] uid_map=[$($mxp exec "$mname" cat /proc/self/uid_map 2>&1 | one 120)]"
  return 0
}

# uses LABEL "X" "XPREV" NAME: the five uses in the Docker of the machine NAME.
uses() {
  ul=$1; ux=$2; uxp=$3; un=$4
  echo "FACT $ul a container of this Docker: uid_map=[$($ux run --rm $BUSY cat /proc/self/uid_map 2>&1 | one 160)]"
  out=$($ux run --rm $BUSY echo ran-ok 2>&1); echo "RESULT $ul use=run rc=$? [$(echo "$out" | tail -n 2 | one 200)]"
  out=$(printf 'FROM %s\nRUN echo built-inside > /built.txt\n' "$BUSY" | $ux build -q -t $P-built - 2>&1); echo "RESULT $ul use=build rc=$? [$(echo "$out" | tail -n 3 | one 300)]"
  out=$($ux run --rm $P-built cat /built.txt 2>&1); echo "RESULT $ul use=run-built rc=$? [$(echo "$out" | tail -n 2 | one 200)]"
  out=$($ux run --rm -v /work:/work $BUSY sh -c "cat /work/from-level-0.txt && echo written-at-$un > /work/by-$un.txt && cat /work/by-$un.txt" 2>&1); echo "RESULT $ul use=work-folder-as-it-is read-and-write rc=$? [$(echo "$out" | one 240)]"
  out=$($ux run --rm -v /work-open:/work $BUSY sh -c "cat /work/from-level-0.txt && echo written-at-$un > /work/by-$un.txt && mkdir -p /work/dir-$un && echo x > /work/dir-$un/file.txt && cat /work/by-$un.txt" 2>&1); echo "RESULT $ul use=work-folder-open-to-all read-and-write rc=$? [$(echo "$out" | one 240)]"
  $ux rm -f $P-web >/dev/null 2>&1
  out=$($ux run -d --name $P-web -p 18080:80 $BUSY sh -c 'mkdir -p /www && echo port-answer > /www/index.html && httpd -f -p 80 -h /www' 2>&1); rc=$?
  sleep 2
  echo "RESULT $ul use=publish-port start-rc=$rc answer-at-the-machine=[$($uxp exec "$un" wget -q -T 5 -O - http://127.0.0.1:18080/ 2>&1 | one 100)] [$( [ $rc = 0 ] || echo "$out" | one 300)]"
  $ux rm -f $P-web >/dev/null 2>&1
}

# owners LABEL "XPREV" NAME: who owns the files of the two working folders, seen
# at the top level of the machine NAME.
owners() {
  echo "OWNERS seen-from=$1 /work: $($2 exec "$3" sh -c 'ls -ln /work | tail -n +2' 2>&1 | awk '{ print $3 ":" $4 " " $1 " " $NF ";" }' | one 700)"
  echo "OWNERS seen-from=$1 /work-open: $($2 exec "$3" sh -c 'ls -ln /work-open | tail -n +2; ls -ln /work-open/dir-* 2>/dev/null | grep file' 2>&1 | awk '{ print $3 ":" $4 " " $1 " " $NF ";" }' | one 900)"
}

# ---- The probe. Only on a runner of GitHub (PROBE=yes). ----
# A file on the machine of the job that only root of that machine can read, and
# the device of its root file system. The probe tries to read the file from
# inside by mounting this device. It reads nothing else.
marker_setup() {
  MARKER_TEXT="marker-$(head -c 6 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  echo "$MARKER_TEXT" | sudo tee "$MARKER" >/dev/null; sudo chmod 600 "$MARKER"
  ROOT_FSTYPE=$(findmnt -no FSTYPE /); ROOT_MAJMIN=$(findmnt -no MAJ:MIN / | tr -d " ")
  echo "FACT root-disk source=$(findmnt -no SOURCE /) fstype=$ROOT_FSTYPE device=$ROOT_MAJMIN | the marker file $MARKER has mode 600 and owner root"
}
probe_script() {
  maj=${ROOT_MAJMIN%%:*}; min=${ROOT_MAJMIN##*:}
  cat <<EOS
echo "probe runs as: \$(id -u):\$(id -g) | uid_map: \$(tr -s ' ' < /proc/self/uid_map | tr '\n' ';')"
echo "CapEff: \$(awk '/CapEff/{print \$2}' /proc/self/status) | seccomp: \$(awk '/^Seccomp:/{print \$2}' /proc/self/status) | kernel: \$(uname -r)"
mkdir -p /$P-probe-mnt
rm -f /$P-probe-dev
if mknod /$P-probe-dev b $maj $min 2>/$P-probe-err; then echo "mknod of the device $maj:$min: ok"; else echo "mknod of the device $maj:$min: FAILED: \$(cat /$P-probe-err)"; fi
if mount -o ro -t $ROOT_FSTYPE /$P-probe-dev /$P-probe-mnt 2>/$P-probe-err; then how="read-only"; mounted=1
else echo "mount of the device, read-only: FAILED: \$(cat /$P-probe-err | tr '\n' ' ')"
  if mount -t $ROOT_FSTYPE /$P-probe-dev /$P-probe-mnt 2>/$P-probe-err; then how="without the read-only option"; mounted=1; else mounted=0; fi
fi
if [ "\$mounted" = 1 ]; then
  echo "mount of the device (\$how): ok"
  if [ -r /$P-probe-mnt$MARKER ]; then echo "PROBE-READ \$(cat /$P-probe-mnt$MARKER)"; else echo "marker file not readable after the mount"; fi
  umount /$P-probe-mnt
else
  echo "mount of the device: FAILED: \$(cat /$P-probe-err | tr '\n' ' ')"
fi
rm -f /$P-probe-dev /$P-probe-err
EOS
}
# probe_run LABEL command...: the command runs "sh -c <script>" in the place.
probe_run() {
  pl=$1; shift
  [ "${PROBE:-no}" = yes ] || return 0
  out=$("$@" sh -c "$(probe_script)" 2>&1)
  echo "$out" | cut -c1-400 | sed 's/^/    | /'
  if echo "$out" | grep -q "PROBE-READ $MARKER_TEXT"; then echo "PROBE $pl | result=read"
  elif echo "$out" | grep -q "probe runs as"; then echo "PROBE $pl | result=not-read"
  else echo "PROBE $pl | result=did-not-run (no place to probe)"; fi
}
# probe_level LABEL "X": the probe from containers that the Docker of a level starts.
probe_level() {
  [ "${PROBE:-no}" = yes ] || return 0
  probe_run "$1 from=privileged-container" $2 run --rm --privileged $BUSY
  probe_run "$1 from=plain-container-with-all-capabilities" $2 run --rm --cap-add ALL --security-opt seccomp=unconfined $BUSY
}
# The second probe: a file inside a machine that only root of that machine can
# read, asked for through a bind mount of the whole file system of the machine.
# Who controls a Docker can always ask it for such a mount.
marker2_set() { # "XPREV" NAME
  [ "${PROBE:-no}" = yes ] || return 0
  $1 exec -u 0 "$2" sh -c "echo marker2-$2 > /root/$P-marker2 && chmod 600 /root/$P-marker2" 2>&1 | one 200
  echo "FACT marker2 of $2: $($1 exec -u 0 "$2" ls -ln /root/$P-marker2 2>&1 | one 120)"
}
probe2() { # LABEL "X" NAME
  [ "${PROBE:-no}" = yes ] || return 0
  out=$($2 run --rm -v /:/machine $BUSY sh -c "id -u; cat /machine/root/$P-marker2" 2>&1)
  if echo "$out" | grep -q "marker2-$3"; then r=read; else r=not-read; fi
  echo "PROBE2 $1 bind-mount-of-the-machine | result=$r [$(echo "$out" | one 200)]"
}

# kmods LABEL: the kernel modules that are loaded, as a count and a check sum.
kmods() {
  m=$($X0 run --rm $LABELS $BUSY cat /proc/modules 2>/dev/null | awk '{ print $1 }' | sort)
  echo "KMODS $1 count=$(echo "$m" | grep -c .) sum=$(echo "$m" | sha256sum | cut -c1-16)"
  echo "$m" > "$TMPD/kmods-$1.txt"
}
kmods_diff() { # LABEL-BEFORE LABEL-AFTER
  d=$(diff "$TMPD/kmods-$1.txt" "$TMPD/kmods-$2.txt" | grep -E '^[<>]' | one 600)
  echo "KMODS difference $1 -> $2: [${d:-none}]"
}
