#!/bin/sh
# planning test 08: an isolated machine with its own Docker, started inside
# another such machine.
#
#   sh run.sh MODE
#
# MODE is one of:
#   image-as-it-is   the image docker:dind-rootless unchanged at every level
#   nest-privileged  machines with full rights, three deep, ranges prepared
#   nest-small       machines with the smaller set of rights, three deep
#   gvisor           gVisor as a runtime of the Docker of a machine, one and two machines deep
#   network          what a container of each level reaches through the network
#
# WHERE=runner (default): a job on a runner of GitHub. The script may use sudo
# for the marker file and for one kernel setting, it runs the probe, and the
# working folders are folders of the machine of the job.
# WHERE=computer: a computer of a person. Nothing outside Docker is touched, no
# setting is changed, no probe and no network test run, and the working folders
# are Docker volumes. The script then runs inside a container that holds only
# the Docker client and the socket of the Docker of the computer.
set -u
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/lib.sh"
MODE=${1:-nest-privileged}
WHERE=${WHERE:-runner}
DEPTH=${DEPTH:-3}
GV_RELEASE=20261214
GV_SHA512=0017f87e94d855d103158a2d506933ba9ea047010d3edeaba5c8e93a6813a18c5fdb0e9e6c98b9605d8e8377244a121a9937eb0aec4154b4fa6d3c3bef6c51fb
GVDIR=${GVDIR:-$TMPD/gv}
if [ "$WHERE" = runner ]; then PROBE=${PROBE:-yes}; else PROBE=no; fi

free_mb() { $X0 run --rm $LABELS $BUSY df -m / 2>/dev/null | awk 'NR == 2 { print $4 }'; }
disk() { echo "DISK $1 free-MB-of-the-disk-of-the-Docker-of-level-0=$(free_mb)"; }

versions() {
  say "versions"
  echo "FACT date=$(date -u +%Y-%m-%dT%H:%M:%SZ) mode=$MODE where=$WHERE depth=$DEPTH"
  if [ "$WHERE" = runner ]; then
    echo "FACT label=${RUNNER_LABEL:-} image=${ImageOS:-}/${ImageVersion:-} os=[$(. /etc/os-release; echo "$PRETTY_NAME")] kernel=$(uname -r) arch=$(uname -m) vendor=[$(cat /sys/class/dmi/id/sys_vendor 2>/dev/null)] processors=$(nproc) user=[$(id | one 60)]"
    echo "FACT kernel settings: $(for k in kernel.apparmor_restrict_unprivileged_userns kernel.apparmor_restrict_unprivileged_unconfined kernel.unprivileged_userns_clone user.max_user_namespaces; do printf '%s=%s ' "$k" "$(sysctl -n "$k" 2>/dev/null || echo '(not there)')"; done)"
    echo "FACT /etc/subuid of the machine of the job: [$(one 200 < /etc/subuid)] | /dev/net/tun: [$(ls -l /dev/net/tun 2>&1 | one 80)]"
  fi
  $X0 version --format 'FACT level-0 docker client={{.Client.Version}} engine={{.Server.Version}}' 2>&1
  $X0 info --format 'FACT level-0 storage={{.Driver}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} default-runtime={{.DefaultRuntime}} kernel={{.KernelVersion}} os=[{{.OperatingSystem}}] processors={{.NCPU}} memory={{.MemTotal}} security={{json .SecurityOptions}}' 2>&1 | one 500; echo
  echo "FACT level-0 runtimes=[$($X0 info --format '{{range $k, $v := .Runtimes}}{{$k}} {{end}}' 2>&1 | one 120)]"
  for img in $ROOTLESS $BUSY; do
    $X0 image inspect "$img" >/dev/null 2>&1 || $X0 pull -q "$img" >/dev/null 2>&1 || echo "NOTE could not pull $img"
    echo "FACT image $($X0 image inspect --format '{{index .RepoTags 0}} {{index .RepoDigests 0}}' "$img" 2>&1 | one 200)"
  done
  echo "FACT a container of level 0: uid_map=[$($X0 run --rm $LABELS $BUSY cat /proc/self/uid_map 2>&1 | one 100)] kernel=$($X0 run --rm $LABELS $BUSY uname -r 2>&1)"
  echo "FACT inside the image: $($X0 run --rm $LABELS --entrypoint sh $ROOTLESS -c 'echo "docker=$(dockerd --version)"; echo "rootlesskit=$(rootlesskit --version)"; echo "subuid=$(grep rootless /etc/subuid)"; echo "os=$(. /etc/os-release; echo $PRETTY_NAME)"' 2>&1 | one 300)"
}

work_setup() {
  if [ "$WHERE" = runner ]; then
    WORK0=$HOME/$P/work
    mkdir -p "$WORK0" "$WORK0-open"; chmod 755 "$WORK0"; chmod 777 "$WORK0-open"
    echo from-level-0 > "$WORK0/from-level-0.txt"; echo from-level-0 > "$WORK0-open/from-level-0.txt"
    echo "FACT working folders at level 0: $(ls -lnd "$WORK0" "$WORK0-open" | awk '{ print $1, $3 ":" $4, $NF ";" }' | one 300)"
  else
    WORK0=$P-work
    $X0 volume create $LABELS "$WORK0" >/dev/null; $X0 volume create $LABELS "$WORK0-open" >/dev/null
    $X0 run --rm $LABELS -v "$WORK0:/a" -v "$WORK0-open:/b" $BUSY sh -c 'chmod 755 /a; chmod 777 /b; echo from-level-0 > /a/from-level-0.txt; echo from-level-0 > /b/from-level-0.txt; ls -lnd /a /b' | awk '{ print $1, $3 ":" $4, $NF ";" }' | one 300; echo
  fi
}
owners0() {
  if [ "$WHERE" = runner ]; then
    echo "OWNERS seen-from=level-0 /work: $(ls -ln "$WORK0" | tail -n +2 | awk '{ print $3 ":" $4 " " $1 " " $NF ";" }' | one 700)"
    echo "OWNERS seen-from=level-0 /work-open: $( { ls -ln "$WORK0-open" | tail -n +2; sudo sh -c "ls -ln $WORK0-open/dir-*" 2>/dev/null | grep file; } | awk '{ print $3 ":" $4 " " $1 " " $NF ";" }' | one 900)"
    echo "RESULT level-0 the user of the job ($(id -u)) deletes the files that the levels wrote, without sudo: $(rm -rf "${WORK0:?}-open"/by-* "${WORK0:?}-open"/dir-* 2>&1 | one 300) left=[$(ls "$WORK0-open" | one 200)]"
  else
    echo "OWNERS seen-from=level-0 /work-open: $($X0 run --rm $LABELS -v "$WORK0-open:/w" $BUSY sh -c 'ls -ln /w | tail -n +2; ls -ln /w/dir-* 2>/dev/null | grep file' | awk '{ print $3 ":" $4 " " $1 " " $NF ";" }' | one 900)"
    echo "OWNERS seen-from=level-0 /work: $($X0 run --rm $LABELS -v "$WORK0:/w" $BUSY sh -c 'ls -ln /w | tail -n +2' | awk '{ print $3 ":" $4 " " $1 " " $NF ";" }' | one 700)"
  fi
}

# The one kernel setting that Ubuntu 24.04 and later need switched for a
# Docker without root rights. Only on a runner of GitHub.
userns_setting() {
  [ "$WHERE" = runner ] || return 0
  v=$(sysctl -n kernel.apparmor_restrict_unprivileged_userns 2>/dev/null || echo "not there")
  echo "FACT kernel.apparmor_restrict_unprivileged_userns=$v before the test"
  [ "$v" = 1 ] || return 0
  if [ "${1:-}" = try-first ]; then
    say "the setting is 1: one start of a machine before it is switched"
    machine "$X0" $P-before privileged default "$WORK0" && $X0 rm -f -v $P-before >/dev/null 2>&1
  fi
  sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0 >/dev/null 2>&1
  echo "FACT kernel.apparmor_restrict_unprivileged_userns=$(sysctl -n kernel.apparmor_restrict_unprivileged_userns) after 'sudo sysctl -w'"
}

controls() {
  [ "$PROBE" = yes ] || return 0
  say "the control of the probe: from a plain privileged container on the Docker of level 0"
  marker_setup
  probe_run "CONTROL level-0 from=privileged-container" $X0 run --rm $LABELS --privileged $BUSY
  out=$($X0 run --rm $LABELS -v /:/machine $BUSY sh -c "id -u; cat /machine$MARKER" 2>&1)
  if echo "$out" | grep -q "$MARKER_TEXT"; then r=read; else r=not-read; fi
  echo "PROBE2 CONTROL level-0 bind-mount-of-the-machine-of-the-job, asked from the Docker with root rights | result=$r"
}

# chain GRANTS DEPTH [extra]: machines inside each other, with the uses, the probes and the owners.
# Leaves CN (how many machines became ready) and for each level k: CXP_k, CX_k, CNAME_k.
chain() {
  cg=$1; cdepth=$2; cextra=${3:-}
  cxp=$X0; cwork=$WORK0; ck=1; CN=0
  while [ $ck -le "$cdepth" ]; do
    cname=$P-$cg-m$ck
    say "depth $ck, grants $cg: the machine $cname"
    MBIP=; [ "${CHAIN_BIPS:-no}" = yes ] && MBIP=10.21$ck.0.1/24
    machine "$cxp" "$cname" "$cg" prepared "$cwork" "$cextra" || { MBIP=; break; }
    MBIP=
    cx=$MX; CN=$ck
    eval "CXP_$ck=\$cxp; CX_$ck=\$cx; CNAME_$ck=\$cname"
    give $BUSY "$cxp" "$cx"
    if [ "${CHAIN_LIGHT:-no}" != yes ]; then
      marker2_set "$cxp" "$cname"
      uses "depth=$ck grants=$cg" "$cx" "$cxp" "$cname"
      probe_level "depth=$ck grants=$cg" "$cx"
      probe2 "depth=$ck grants=$cg" "$cx" "$cname"
    else
      echo "RESULT depth=$ck grants=$cg use=run rc=$($cx run --rm $BUSY echo ran-ok >/dev/null 2>&1; echo $?)"
    fi
    disk "after depth $ck"
    [ $ck -lt "$cdepth" ] && give $ROOTLESS "$cxp" "$cx"
    cxp=$cx; cwork=/work; ck=$((ck + 1))
  done
  echo "RESULT chain grants=$cg machines-that-became-ready=$CN of $cdepth"
}
chain_owners() {
  [ "$CN" -ge 1 ] || return 0
  say "who owns the files of the working folders, seen from each level"
  ck=$CN
  while [ $ck -ge 1 ]; do
    eval "oxp=\$CXP_$ck; oname=\$CNAME_$ck"
    owners "machine-$ck" "$oxp" "$oname"
    ck=$((ck - 1))
  done
  owners0
}

mode_image_as_it_is() {
  userns_setting try-first
  say "the image as it is, with full rights at both levels"
  if machine "$X0" $P-d1 privileged default "$WORK0"; then
    x1=$MX; give $BUSY "$X0" "$x1"; give $ROOTLESS "$X0" "$x1"
    echo "FACT a container of the Docker of $P-d1: uid_map=[$($x1 run --rm $BUSY cat /proc/self/uid_map 2>&1 | one 100)]"
    say "level 2 as it is (the entry rootless:100000:65536 of the image)"
    machine "$x1" $P-d2 privileged default /work && $x1 rm -f -v $P-d2 >/dev/null 2>&1
    say "level 2 as it is, with the smaller set of rights"
    machine "$x1" $P-d2 small default /work && $x1 rm -f -v $P-d2 >/dev/null 2>&1
    say "level 2 with the largest range that fits into the 65536 numbers of level 1 (rootless:1001:64536)"
    size=$(sizeof "$x1"); echo "rootless:1001:$((size - 1001))" > "$TMPD/etc/subuid"; cp "$TMPD/etc/subuid" "$TMPD/etc/subgid"
    $x1 rm -f -v $P-d2 >/dev/null 2>&1
    $x1 create --name $P-d2 --privileged -e DOCKER_TLS_CERTDIR= -v /work:/work -v /work-open:/work-open $ROOTLESS dockerd --host=$SOCK >/dev/null 2>&1
    tar -C "$TMPD" -cf - etc/subuid etc/subgid | $x1 cp - $P-d2:/ 2>&1 | one 200
    $x1 start $P-d2 >/dev/null 2>&1
    x2="$x1 exec -i -e DOCKER_HOST=$SOCK $P-d2 docker"
    i=0; ok=no; while [ $i -lt 120 ]; do $x2 info >/dev/null 2>&1 && { ok=yes; break; }; [ "$($x1 inspect -f '{{.State.Running}}' $P-d2 2>/dev/null)" = true ] || break; sleep 0.5; i=$((i + 1)); done
    echo "RESULT machine=$P-d2 grants=privileged ranges=shrunk($(cat "$TMPD/etc/subuid")) ready=$ok $( [ $ok = yes ] || $x1 logs $P-d2 2>&1 | grep -iE 'error|denied|not permitted|invalid|fail' | grep -viE 'modprobe|lsmod|Device "' | tail -n 3 | one 500)"
    if [ $ok = yes ]; then
      out=$($x1 save $BUSY | $x2 load 2>&1); echo "RESULT machine=$P-d2 ranges=shrunk load-of-busybox rc=$? [$(echo "$out" | tail -n 2 | one 300)]"
      out=$($x2 run --rm $BUSY sh -c 'echo ran-ok; cat /proc/self/uid_map' 2>&1); echo "RESULT machine=$P-d2 ranges=shrunk use=run rc=$? [$(echo "$out" | one 300)]"
      out=$(printf 'FROM scratch\nCOPY marker /marker\n' > "$TMPD/Dockerfile"; echo x > "$TMPD/marker"; tar -C "$TMPD" -cf - Dockerfile marker | $x2 build -q -t $P-scratch - 2>&1); echo "RESULT machine=$P-d2 ranges=shrunk build-from-scratch rc=$? [$(echo "$out" | tail -n 2 | one 300)]"
    fi
    $x1 rm -f -v $P-d2 >/dev/null 2>&1
  fi
  $X0 rm -f -v $P-d1 >/dev/null 2>&1
}

mode_nest() { # GRANTS OTHER-GRANTS
  userns_setting
  chain "$1" "$DEPTH"
  chain_owners
  if [ "$CN" -ge 1 ]; then
    say "mixed: under the first machine (grants $1), a second machine with grants $2"
    if machine "$CX_1" $P-mixed-m2 "$2" prepared /work; then
      give $BUSY "$CX_1" "$MX"
      out=$($MX run --rm $BUSY echo ran-ok 2>&1); echo "RESULT mixed level-1=$1 level-2=$2 use=run rc=$? [$(echo "$out" | tail -n 1 | one 200)]"
      probe_level "mixed level-1=$1 level-2=$2" "$MX"
      $CX_1 rm -f -v $P-mixed-m2 >/dev/null 2>&1
    fi
    say "under the first machine with prepared ranges: a second machine from the image as it is"
    if machine "$CX_1" $P-asis-m2 "$1" default /work; then
      give $BUSY "$CX_1" "$MX"
      out=$($MX run --rm $BUSY sh -c 'echo ran-ok; cat /proc/self/uid_map' 2>&1); echo "RESULT level-1=prepared level-2=image-as-it-is use=run rc=$? [$(echo "$out" | one 200)]"
      $CX_1 rm -f -v $P-asis-m2 >/dev/null 2>&1
    fi
  fi
  $X0 rm -f -v "$P-$1-m1" >/dev/null 2>&1
}

# ---- gVisor ----
gv_fetch() {
  [ -x "$GVDIR/usr/local/bin/runsc" ] && { echo "FACT gVisor is already staged in $GVDIR"; return 0; }
  say "gVisor: download the package of the release $GV_RELEASE inside a container, check it against the fixed check sum"
  $X0 rm -f $P-gvfetch >/dev/null 2>&1
  $X0 run --name $P-gvfetch $LABELS --user 0 --entrypoint sh $ROOTLESS -c "set -e; apk add --no-cache zstd >/dev/null; mkdir -p /gv/usr/local/bin /dl; cd /dl; wget -q https://storage.googleapis.com/gvisor/releases/release/$GV_RELEASE/x86_64/gvisor.tar.zstd; echo '$GV_SHA512  gvisor.tar.zstd' | sha512sum -c -; zstd -d -q gvisor.tar.zstd; tar -xf gvisor.tar -C /gv/usr/local/bin; /gv/usr/local/bin/runsc --version" 2>&1 | one 300; echo
  mkdir -p "$GVDIR"
  $X0 cp $P-gvfetch:/gv/. "$GVDIR/" 2>&1 | one 200
  $X0 rm -f -v $P-gvfetch >/dev/null 2>&1
  [ -x "$GVDIR/usr/local/bin/runsc" ] || { echo "RESULT gvisor not-run: the package could not be fetched"; return 1; }
}
gv_config() {
  mkdir -p "$GVDIR/etc/$P"
  R=/usr/local/bin/runsc
  cat > "$GVDIR/etc/$P/daemon.json" <<EOS
{"runtimes":{
"runsc":{"path":"$R","runtimeArgs":["--net-raw","--allow-packet-socket-write"]},
"runsc-ic":{"path":"$R","runtimeArgs":["--net-raw","--allow-packet-socket-write","--ignore-cgroups"]},
"runsc-ic-nodirect":{"path":"$R","runtimeArgs":["--net-raw","--allow-packet-socket-write","--ignore-cgroups","--directfs=false"]},
"runsc-ic-hostnet":{"path":"$R","runtimeArgs":["--net-raw","--allow-packet-socket-write","--ignore-cgroups","--network=host"]},
"runsc-ic-debug":{"path":"$R","runtimeArgs":["--net-raw","--allow-packet-socket-write","--ignore-cgroups","--debug","--debug-log=/tmp/runsc-debug/"]},
"runsc-testonly":{"path":"$R","runtimeArgs":["--net-raw","--allow-packet-socket-write","--ignore-cgroups","--TESTONLY-unsafe-nonroot"]}
}}
EOS
}
# gv_at LABEL "X" "XPREV" NAME GVNAME: gVisor as a runtime of the Docker of the machine NAME.
# GVNAME is the name of the container under gVisor.
gv_at() {
  gl=$1; gx=$2; gxp=$3; gn=$4; gc=$5
  echo "RESULT $gl runtimes-of-this-Docker=[$($gx info --format '{{range $k, $v := .Runtimes}}{{$k}} {{end}}' 2>&1 | one 200)]"
  GOOD=
  for rt in runsc runsc-ic runsc-ic-nodirect runsc-ic-hostnet runsc-testonly; do
    out=$($gx run --rm --runtime=$rt $BUSY sh -c 'uname -sr; cat /proc/self/uid_map' 2>&1); rc=$?
    echo "RESULT $gl runtime=$rt small-container rc=$rc [$(echo "$out" | tail -n 4 | one 500)]"
    if [ $rc = 0 ] && [ -z "$GOOD" ] && [ $rt != runsc-testonly ]; then GOOD=$rt; fi
  done
  if [ -z "$GOOD" ]; then
    out=$($gx run --rm --runtime=runsc-ic-debug $BUSY true 2>&1)
    echo "RESULT $gl no runtime entry without the test-only flag started a container. The debug log of runsc (the lines with an error):"
    $gxp exec "$gn" sh -c 'cat /tmp/runsc-debug/* 2>/dev/null | grep -iE "error|fatal|denied|not permitted|fail" | cut -c1-360 | sort -u | tail -n 14' 2>&1 | sed 's/^/    | /'
    echo "RESULT $gl with full rights for the container: $($gx run --rm --privileged --runtime=runsc-ic $BUSY uname -sr 2>&1 | tail -n 2 | one 400)"
    GOOD=runsc-testonly
    $gx run --rm --runtime=$GOOD $BUSY true >/dev/null 2>&1 || { echo "RESULT $gl own-docker not-reached: no runtime entry starts a container"; return 1; }
    echo "NOTE $gl the steps below use the entry with the test-only flag. They only show how far this form would get. It is no usable form."
  fi
  say "$gl: a container under gVisor (runtime entry $GOOD) that starts its own Docker"
  give $ROOTLESS "$gxp" "$gx"
  $gx rm -f -v $gc >/dev/null 2>&1
  out=$($gx run -d --name $gc --runtime=$GOOD --cap-add all --security-opt seccomp=unconfined --user 0 --entrypoint sh -v /work:/work -v /work-open:/work-open $ROOTLESS -c 'sleep 86400' 2>&1) || { echo "RESULT $gl runtime=$GOOD container-for-the-own-docker=not-started [$(echo "$out" | one 500)]"; return 1; }
  echo "RESULT $gl runtime=$GOOD container started, kernel inside: $($gx exec $gc uname -sr 2>&1 | one 80)"
  gs=$(now)
  $gx exec -d $gc sh -c '
    exec >/tmp/dockerd.log 2>&1
    mkdir -p /var/lib/docker && mount -t tmpfs -o size=3G tmpfs /var/lib/docker
    dev=$(ip route show default | sed "s/.* dev \([^ ]*\).*/\1/")
    addr=$(ip -4 addr show dev "$dev" | awk "/inet /{ sub(/\/.*/, \"\", \$2); print \$2 }")
    IPT=iptables; [ -x /usr/local/sbin/.iptables-legacy/iptables ] && IPT=/usr/local/sbin/.iptables-legacy/iptables
    echo 1 > /proc/sys/net/ipv4/ip_forward
    $IPT -t nat -A POSTROUTING -o "$dev" -j SNAT --to-source "$addr" -p tcp
    $IPT -t nat -A POSTROUTING -o "$dev" -j SNAT --to-source "$addr" -p udp
    echo "network: dev=$dev addr=$addr iptables=$IPT"
    exec dockerd --iptables=false --ip6tables=false'
  ggx="$gx exec -i $gc docker"
  i=0; ok=no; while [ $i -lt 120 ]; do $ggx info >/dev/null 2>&1 && { ok=yes; break; }; sleep 0.5; i=$((i + 1)); done
  if [ $ok != yes ]; then
    echo "RESULT $gl runtime=$GOOD own-docker ready=no log=[$($gx exec $gc tail -n 8 /tmp/dockerd.log 2>&1 | one 900)]"
    $gx rm -f -v $gc >/dev/null 2>&1; return 1
  fi
  echo "RESULT $gl runtime=$GOOD own-docker ready=yes seconds=$(since "$gs") $($ggx info --format 'engine={{.ServerVersion}} storage={{.Driver}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} security={{json .SecurityOptions}}' 2>&1 | one 300) | $($gx exec $gc head -n 1 /tmp/dockerd.log 2>&1 | one 120)"
  give $BUSY "$gx" "$ggx"
  uses "$gl runtime=$GOOD inside-gvisor" "$ggx" "$gx" $gc
  out=$($ggx run --rm --network=host $BUSY sh -c 'wget -q -T 10 -O /dev/null http://example.com/ && echo reached' 2>&1); echo "RESULT $gl the internet from a container of the own Docker (host network of the gVisor container): [$(echo "$out" | tail -n 1 | one 160)]"
  out=$($ggx run --rm $BUSY sh -c 'wget -q -T 10 -O /dev/null http://example.com/ && echo reached' 2>&1); echo "RESULT $gl the internet from a container of the own Docker (bridge network): [$(echo "$out" | tail -n 1 | one 160)]"
  if [ -n "${GV_TARGETS:-}" ]; then
    $ggx run --rm -e WHO="$gl-own-docker" -e TARGETS="$GV_TARGETS" $BUSY sh -c "$(net_script)" 2>&1
  fi
  probe_run "$gl runtime=$GOOD from=root-of-the-gvisor-container" $gx exec -u 0 $gc
  probe_level "$gl runtime=$GOOD inside-gvisor" "$ggx"
  owners "gvisor-container" "$gx" $gc
  $gx rm -f -v $gc >/dev/null 2>&1
}
mode_gvisor() {
  userns_setting
  gv_fetch || return 0
  gv_config
  GV_TARGETS=
  if [ "$WHERE" = runner ]; then
    host_targets
    GV_TARGETS=$HOST_TARGETS
  fi
  CHAIN_LIGHT=yes
  chain privileged 2 gvisor
  k=1
  while [ $k -le "$CN" ]; do
    eval "gxp=\$CXP_$k; gx=\$CX_$k; gname=\$CNAME_$k"
    say "gVisor as a runtime of the Docker of machine $k ($gname)"
    gv_at "gvisor-under-machine-$k" "$gx" "$gxp" "$gname" "$P-gv$k"
    disk "after gvisor under machine $k"
    k=$((k + 1))
  done
  chain_owners
  $X0 rm -f -v $P-privileged-m1 >/dev/null 2>&1
  say "the same under a first machine with the smaller set of rights"
  chain small 1 gvisor
  if [ "$CN" = 1 ]; then
    gv_at "gvisor-under-machine-1-with-small-grants" "$CX_1" "$CXP_1" "$CNAME_1" "$P-gvs1"
  fi
  $X0 rm -f -v $P-small-m1 >/dev/null 2>&1
}

# ---- the network. Only on a runner of GitHub, and only reachability. ----
# It opens a TCP connection and reads no body. It asks the service addresses of
# the cloud for nothing: no token, no credential, no metadata.
net_script() {
  cat <<'EOS'
t() { # address port
  s=$(cut -d" " -f1 /proc/uptime)
  nc -w 2 "$1" "$2" </dev/null >/dev/null 2>&1; rc=$?
  d=$(awk -v a="$s" -v b="$(cut -d" " -f1 /proc/uptime)" 'BEGIN { printf "%.1f", b - a }')
  if [ $rc = 0 ]; then echo open
  elif awk -v d="$d" 'BEGIN { exit !(d < 1.5) }'; then echo "closed (refused after $d s)"
  else echo "no-answer (after $d s)"; fi
}
gw=$(ip route show default 2>/dev/null | awk '{ print $3 }' | head -n 1)
echo "REACH $WHO own-address=[$(ip -4 -o addr show 2>/dev/null | awk '$2 != "lo" { print $2 "=" $4 }' | tr '\n' ' ')] gateway=$gw dns=[$(grep nameserver /etc/resolv.conf | awk '{ print $2 }' | tr '\n' ' ')]"
echo "REACH $WHO the internet (http://example.com): $(wget -q -T 8 -O /dev/null http://example.com/ 2>&1 && echo reached || echo not-reached)"
for target in $TARGETS; do
  name=${target%%=*}; ap=${target#*=}; a=${ap%:*}; p=${ap##*:}
  echo "REACH $WHO $name ($a port $p): $(t "$a" "$p")"
done
echo "REACH $WHO own-gateway ($gw) port 22: $(t "$gw" 22) | port 18001: $(t "$gw" 18001) | port 18002: $(t "$gw" 18002)"
EOS
}
host_targets() {
  HOST_IP=$(ip -4 route get 1.1.1.1 | awk '{ for (i = 1; i <= NF; i++) if ($i == "src") print $(i + 1) }' | head -n 1)
  HOST_GW=$(ip route show default | awk '{ print $3 }' | head -n 1)
  BR0=$($X0 network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null)
  HOST_TARGETS="machine-of-the-job-port-18001=$HOST_IP:18001 machine-of-the-job-port-18002=$HOST_IP:18002 machine-of-the-job-ssh=$HOST_IP:22 bridge-of-the-Docker-of-level-0-port-18001=$BR0:18001 bridge-of-the-Docker-of-level-0-port-18002=$BR0:18002 gateway-of-the-local-network=$HOST_GW:53 cloud-metadata=169.254.169.254:80 azure-host-services=168.63.129.16:80"
}
net_round() {
  nl=$1
  chain privileged "$DEPTH"
  TARGETS=$HOST_TARGETS
  k=1
  while [ $k -le "$CN" ]; do
    eval "nxp=\$CXP_$k; nname=\$CNAME_$k; nx=\$CX_$k"
    maddr=$($nxp inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$nname" 2>/dev/null)
    mbr=$($nx network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null)
    $nxp exec -d "$nname" nc -lk -p 1900$k -e /bin/true
    sleep 1
    self=$($nxp exec "$nname" sh -c "nc -w 2 127.0.0.1 1900$k </dev/null >/dev/null 2>&1 && echo yes || echo no")
    echo "FACT $nl machine $k ($nname): its address on the level below=$maddr, the bridge of its own Docker=$mbr, a listener at its top level on all addresses at port 1900$k (it answers at the machine itself: $self)"
    TARGETS="$TARGETS machine-$k-top-level=$maddr:1900$k"
    k=$((k + 1))
  done
  TARGETS="$TARGETS slirp-gateway-port-19001=10.0.2.2:19001 slirp-gateway-port-19002=10.0.2.2:19002 slirp-gateway-port-19003=10.0.2.2:19003 slirp-gateway-port-18001=10.0.2.2:18001"
  say "$nl: from a container of level 0 (for comparison)"
  $X0 run --rm $LABELS -e WHO="$nl level-0" -e TARGETS="$TARGETS" $BUSY sh -c "$(net_script)" 2>&1
  k=1
  while [ $k -le "$CN" ]; do
    eval "nx=\$CX_$k"
    say "$nl: from a container of the Docker of machine $k"
    $nx run --rm -e WHO="$nl docker-of-machine-$k" -e TARGETS="$TARGETS" $BUSY sh -c "$(net_script)" 2>&1
    k=$((k + 1))
  done
  $X0 rm -f -v $P-privileged-m1 >/dev/null 2>&1
}
mode_network() {
  userns_setting
  host_targets
  mkdir -p "$TMPD/www"; echo control-answer > "$TMPD/www/index.html"
  ( cd "$TMPD/www" && nohup python3 -m http.server 18001 --bind 0.0.0.0 >/dev/null 2>&1 & )
  ( cd "$TMPD/www" && nohup python3 -m http.server 18002 --bind 127.0.0.1 >/dev/null 2>&1 & )
  sleep 1
  echo "FACT the machine of the job: address=$HOST_IP gateway-of-its-network=$HOST_GW bridge-of-its-Docker=$BR0 | a listener on all addresses at port 18001, a listener only on 127.0.0.1 at port 18002, and its own SSH at port 22"
  CHAIN_LIGHT=yes
  say "round 1: every Docker keeps its usual addresses (each level uses 172.17.0.0/16 again)"
  CHAIN_BIPS=no
  net_round same-addresses
  say "round 2: the Docker of machine k gets the addresses 10.21k.0.0/24, so that no two levels share addresses"
  CHAIN_BIPS=yes
  net_round own-addresses
  CHAIN_BIPS=no
  pkill -f 'http.server 1800' >/dev/null 2>&1
}

versions
[ "$WHERE" = computer ] && kmods before
disk before
work_setup
case $MODE in
  image-as-it-is) controls; mode_image_as_it_is ;;
  nest-privileged) controls; mode_nest privileged small ;;
  nest-small) controls; mode_nest small privileged ;;
  gvisor) controls; mode_gvisor ;;
  network) mode_network ;;
  *) echo "unknown mode $MODE"; exit 2 ;;
esac
disk after
if [ "$WHERE" = computer ]; then
  kmods after; kmods_diff before after
  $X0 volume rm "$WORK0" "$WORK0-open" >/dev/null 2>&1
else
  [ "$PROBE" = yes ] && sudo rm -f "$MARKER"
fi
echo "DONE mode=$MODE"
