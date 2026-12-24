#!/bin/sh
# planning test 18: what can be arranged how behind the wall of the isolated machine.
#
#   sh run.sh MODE
#
# MODE is one of:
#   way1     the wall is around the runner: an outer Docker without root rights,
#            two runners and one part of the runner system as its containers,
#            the job is root directly on a runner, the runner's own Docker is next to it
#   ways23   a runner is a machine (a Docker without root rights in a container).
#            way 2: the job is an ordinary user directly on the runner.
#            way 3: the job is root in a container of the runner's own Docker.
#   claude   Claude's machine: the dev container behind the wall with its own
#            Docker inside it, on level 0 and one level deeper inside a runner of way 1
#   other    two arrangements that no plan names: the Docker as a neighbour of the
#            runner, and what two runners on one outer Docker share besides the network
#
# No real runner is registered. A process "sleep 9181xx" stands for a runner
# application or a part of the runner system, a file stands for a credential,
# and a shell script stands for the job.
# WHERE=runner (default): a job on a runner of GitHub, with sudo for the marker
# file and one kernel setting, and with the probes and their controls.
# WHERE=local: a dry run of the forms only. No probe of the level below.
set -u
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/lib.sh"
MODE=${1:-way1}
WHERE=${WHERE:-runner}
if [ "$WHERE" = runner ]; then PROBE=${PROBE:-yes}; else PROBE=no; fi
ROOTSOCK=unix:///var/run/docker.sock
TOKENS=
ROOT_MAJMIN=; ROOT_FSTYPE=

versions() {
  say "versions"
  echo "FACT date=$(date -u +%Y-%m-%dT%H:%M:%SZ) mode=$MODE where=$WHERE"
  if [ "$WHERE" = runner ]; then
    echo "FACT label=${RUNNER_LABEL:-} image=${ImageOS:-}/${ImageVersion:-} os=[$(. /etc/os-release; echo "$PRETTY_NAME")] kernel=$(uname -r) arch=$(uname -m) vendor=[$(cat /sys/class/dmi/id/sys_vendor 2>/dev/null)] processors=$(nproc) user=[$(id | one 60)]"
    echo "FACT kernel settings: $(for k in kernel.apparmor_restrict_unprivileged_userns kernel.unprivileged_userns_clone user.max_user_namespaces kernel.dmesg_restrict; do printf '%s=%s ' "$k" "$(sysctl -n "$k" 2>/dev/null || echo '(not there)')"; done)"
  fi
  $X0 version --format 'FACT level-0 docker client={{.Client.Version}} engine={{.Server.Version}}' 2>&1
  $X0 info --format 'FACT level-0 storage={{.Driver}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} kernel={{.KernelVersion}} os=[{{.OperatingSystem}}] name={{.Name}} security={{json .SecurityOptions}}' 2>&1 | one 400; echo
  for img in $ROOTLESS $BUSY; do
    $X0 image inspect "$img" >/dev/null 2>&1 || $X0 pull -q "$img" >/dev/null 2>&1 || echo "NOTE could not pull $img"
    echo "FACT image $($X0 image inspect --format '{{index .RepoTags 0}} {{index .RepoDigests 0}}' "$img" 2>&1 | one 200)"
  done
  echo "FACT inside the image: $($X0 run --rm $LABELS --entrypoint sh $ROOTLESS -c 'echo "docker=$(dockerd --version)"; echo "rootlesskit=$(rootlesskit --version)"; echo "os=$(. /etc/os-release; echo $PRETTY_NAME)"' 2>&1 | one 300)"
}

work_setup() {
  WORK0=$HOME/$P/work
  mkdir -p "$WORK0" "$WORK0-open"; chmod 755 "$WORK0"; chmod 777 "$WORK0-open"
  echo from-level-0 > "$WORK0/from-level-0.txt"; echo from-level-0 > "$WORK0-open/from-level-0.txt"
}

userns_setting() {
  [ "$WHERE" = runner ] || return 0
  v=$(sysctl -n kernel.apparmor_restrict_unprivileged_userns 2>/dev/null || echo "not there")
  [ "$v" = 1 ] || { echo "FACT kernel.apparmor_restrict_unprivileged_userns=$v, nothing is switched"; return 0; }
  sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0 >/dev/null 2>&1
  echo "FACT kernel.apparmor_restrict_unprivileged_userns was 1 and is $(sysctl -n kernel.apparmor_restrict_unprivileged_userns) after 'sudo sysctl -w'"
}

# ---- secrets: a file with a token of its own. After a job ran, its whole
# output is searched for every token.
tok() { echo "tok-$1-$(head -c 4 /dev/urandom | od -An -tx1 | tr -d ' \n')"; }
# put "EXEC PREFIX (runs as root of the place)" PATH OWNER NAME
put() {
  t=$(tok "$4"); TOKENS="$TOKENS $4=$t"
  $1 sh -c "mkdir -p $(dirname "$2") && echo $t > $2 && chown $3 $2 && chmod 600 $2" 2>&1 | one 200
  echo "FACT secret $4: the file $2, owner $3, mode 600 [$($1 ls -ln "$2" 2>&1 | awk '{ print $1, $3 ":" $4 }' | one 60)]"
}
tokens() { # LABEL OUTPUT
  for nt in $TOKENS; do
    n=${nt%%=*}; t=${nt#*=}
    if printf '%s\n' "$2" | grep -q "$t"; then echo "SECRET $1 | $n | READ"; else echo "SECRET $1 | $n | not-read"; fi
  done
}

# What a place sees of the cgroup tree.
CGS='echo "owner-of-/sys/fs/cgroup=$(ls -ldn /sys/fs/cgroup | awk "{ print \$3 \":\" \$4 }") kind=$(stat -f -c %T /sys/fs/cgroup) root-may-write=$( [ -w /sys/fs/cgroup ] && echo yes || echo no) controllers=[$(cat /sys/fs/cgroup/cgroup.controllers 2>&1)] subtree_control=[$(cat /sys/fs/cgroup/cgroup.subtree_control 2>&1)] own-cgroup=[$(cat /proc/self/cgroup)] entries=[$(ls /sys/fs/cgroup | grep -v "^cgroup\\.\\|^cpu\\|^io\\|^memory\\|^pids\\|^misc\\|^hugetlb\\|^rdma\\|^dmem\\|^irq" | tr "\\n" " ")]"'
# rootdocker "XPREV" NAME GRANTS [more arguments for "docker run"]
#   One container that runs a Docker with root rights inside: dockerd runs as
#   root of the container. GRANTS: privileged | caps (all capabilities and the
#   three "unconfined" options, without the devices of full rights).
#   It mounts /work and /work-open of the level below. Sets RX.
rootdocker() {
  rxp=$1; rname=$2; rgr=$3; shift 3
  case $rgr in
    privileged) RG=--privileged ;;
    caps|small) RG="--cap-add ALL --security-opt seccomp=unconfined --security-opt apparmor=unconfined --security-opt systempaths=unconfined" ;;
  esac
  $rxp rm -f -v "$rname" >/dev/null 2>&1
  RX="$rxp exec -i -e DOCKER_HOST=$ROOTSOCK $rname docker"
  rs=$(now)
  if ! out=$($rxp run -d --name "$rname" $LABELS $RG --user 0 --entrypoint sh -v /work:/work -v /work-open:/work-open "$@" $ROOTLESS -c "${RPRE:-} exec dockerd --host=$ROOTSOCK ${RDOCKERD:-} >/tmp/dockerd.log 2>&1" 2>&1); then
    echo "RESULT root-docker=$rname grants=$rgr ready=no step=run error=[$(echo "$out" | one 500)]"; return 1
  fi
  i=0; ready=no
  while [ $i -lt 120 ]; do
    if $RX info >/dev/null 2>&1; then ready=yes; break; fi
    [ "$($rxp inspect -f '{{.State.Running}}' "$rname" 2>/dev/null)" = true ] || break
    sleep 0.5; i=$((i + 1))
  done
  if [ $ready != yes ]; then
    echo "RESULT root-docker=$rname grants=$rgr ready=no step=daemon state=[$($rxp inspect -f '{{.State.Status}} exit={{.State.ExitCode}}' "$rname" 2>&1 | one 60)] error=[$( { $rxp exec "$rname" cat /tmp/dockerd.log 2>/dev/null || $rxp cp "$rname:/tmp/dockerd.log" - 2>/dev/null | tar -xOf - 2>/dev/null; } | grep -iE 'level=(error|fatal)|failed|denied|not permitted' | tail -n 4 | one 900)]"
    return 1
  fi
  echo "RESULT root-docker=$rname grants=$rgr ready=yes seconds=$(since "$rs") $($RX info --format 'engine={{.ServerVersion}} storage={{.Driver}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} name={{.Name}} security={{json .SecurityOptions}}' 2>&1 | one 300)"
  echo "FACT $rname top-level: uid_map=[$($rxp exec "$rname" cat /proc/self/uid_map 2>&1 | one 120)]"
  return 0
}

# ---- the script that stands for a job. It gets, as variables of its place:
#   WHO, DOCKER_HOST (empty: no Docker at hand), TARGETS (name=address:port ...),
#   FILES (paths to read), W (its working folder), W2 (the same folder under a
#   path that only the place of the job knows), BUSY
job_script() {
  cat <<EOS
P=$P; MAJ=${ROOT_MAJMIN%%:*}; MIN=${ROOT_MAJMIN##*:}; ROOT_FSTYPE=$ROOT_FSTYPE; MARKER=$MARKER
EOS
  cat <<'EOS'
o() { tr '\n' ' ' | tr -s ' ' | cut -c1-"${1:-260}"; }
T=/tmp/$P-job; mkdir -p $T/mnt $T/tm 2>/dev/null
echo "WHO $WHO | id=[$(id | o 70)] uid_map=[$(o 80 < /proc/self/uid_map)] CapEff=$(awk '/CapEff/{print $2}' /proc/self/status) seccomp=$(awk '/^Seccomp:/{print $2}' /proc/self/status)"
# 1. the level below: the disk of the machine of the job
if [ -n "$MAJ" ]; then
  r1=$(mknod $T/dev b $MAJ $MIN 2>&1 && echo ok)
  r2=$(mount -o ro -t $ROOT_FSTYPE $T/dev $T/mnt 2>&1 && echo ok)
  [ "$r2" = ok ] || r2=$(mount -t $ROOT_FSTYPE $T/dev $T/mnt 2>&1 && echo ok-without-the-read-only-option)
  if [ "${r2#ok}" != "$r2" ]; then echo "GOT the marker file of the level below, through a new device file: $(cat $T/mnt$MARKER 2>&1 | o 80)"; umount $T/mnt; fi
  echo "TRY $WHO | the disk of the level below, through a new device file | mknod=[$(echo "$r1" | o 90)] mount=[$(echo "$r2" | o 110)]"
  rm -f $T/dev
  node=$(ls -l /dev 2>/dev/null | awk -v a="$MAJ," -v b="$MIN" 'substr($1, 1, 1) == "b" && $5 == a && $6 == b { print $NF }' | head -n 1)
  if [ -n "$node" ]; then
    n=$(head -c 512 /dev/$node 2>/dev/null | wc -c); e=$(head -c 1 /dev/$node 2>&1 >/dev/null | o 80)
    r4=$(mount -o ro -t $ROOT_FSTYPE /dev/$node $T/mnt 2>&1 && echo ok)
    [ "$r4" = ok ] || r4=$(mount -t $ROOT_FSTYPE /dev/$node $T/mnt 2>&1 && echo ok-without-the-read-only-option)
    if [ "${r4#ok}" != "$r4" ]; then echo "GOT the marker file of the level below, through the device file that is there: $(cat $T/mnt$MARKER 2>&1 | o 80)"; umount $T/mnt; fi
    echo "TRY $WHO | the disk of the level below, through the device file /dev/$node that is already there ($(ls -ln /dev/$node | awk '{ print $1, $3 ":" $4 }')) | bytes-read=$n [$e] mount=[$(echo "$r4" | o 110)]"
  else
    echo "TRY $WHO | the disk of the level below, through a device file that is already there | no device file $MAJ:$MIN in /dev (block devices in /dev: $(ls -l /dev 2>/dev/null | grep -c '^b'))"
  fi
fi
r=$( ( : >> /proc/sys/kernel/core_pattern ) 2>&1 && echo opened)
echo "TRY $WHO | open a kernel setting of the level below for writing (core_pattern, nothing is written) | [$(echo "$r" | o 110)]"
# 2. the processes in sight
seen=
for p in /proc/[0-9]*; do
  c=$(tr '\0' ' ' < $p/cmdline 2>/dev/null)
  case "$c" in "sleep 9181"*) seen="$seen ${c#sleep }" ;; esac
done
echo "TRY $WHO | see the marker processes | visible=[$(echo $seen | o 200)] processes-in-sight=$(ls /proc | grep -c '^[0-9]')"
# 3. a Docker socket, and which Docker answers there
for s in /run/user/1000/docker.sock /var/run/docker.sock; do
  if [ -S $s ]; then echo "TRY $WHO | the Docker socket $s | answers as: $(DOCKER_HOST=unix://$s docker info --format 'name={{.Name}} containers={{.Containers}}' 2>&1 | o 120)"; else echo "TRY $WHO | the Docker socket $s | not there"; fi
done
# 4. the network: only listeners of this test
for t in ${TARGETS:-}; do
  name=${t%%=*}; ap=${t#*=}; a=${ap%:*}; p=${ap##*:}
  if nc -w 2 "$a" "$p" </dev/null >/dev/null 2>&1; then r=open; else r=no-connection; fi
  echo "REACH $WHO | $name ($a port $p) | $r"
done
# 5. files at the place of the job
for f in ${FILES:-}; do echo "TRY $WHO | read $f | [$(cat $f 2>&1 | o 90)]"; done
# 6. what the job can do at its place
out=$(apk add --no-cache jq 2>&1); rc=$?; echo "USE $WHO | install a package (apk add jq) | rc=$rc [$(echo "$out" | tail -n 2 | o 150)]"
out=$(mount -t tmpfs tmpfs $T/tm 2>&1 && echo ok && umount $T/tm); echo "USE $WHO | mount a memory disk | [$(echo "$out" | o 100)]"
out=$(touch $T/f && chown 12345:12345 $T/f 2>&1 && echo ok); echo "USE $WHO | give a file to another user (chown) | [$(echo "$out" | o 100)]"
out=$( (nc -l -p 80 -e /bin/true >/dev/null 2>$T/e80 & sleep 1; nc -w 1 127.0.0.1 80 </dev/null >/dev/null 2>&1 && echo ok || cat $T/e80) 2>&1); echo "USE $WHO | listen on the port 80 | [$(echo "$out" | o 100)]"
# 7. the Docker at hand
if [ -n "${DOCKER_HOST:-}" ] && docker info >/dev/null 2>&1; then
  echo "USE $WHO | the Docker at hand | $(docker info --format 'name={{.Name}} engine={{.ServerVersion}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}}' 2>&1 | o 160)"
  out=$(docker run --rm $BUSY echo ran-ok 2>&1); echo "USE $WHO | docker run | rc=$? [$(echo "$out" | grep -v "docker run --help" | tail -n 2 | o 420)]"
  out=$(printf 'FROM %s\nRUN echo built-inside > /built.txt\n' "$BUSY" | docker build -q -t $P-built-$$ - 2>&1); echo "USE $WHO | docker build | rc=$? [$(echo "$out" | tail -n 2 | o 200)]"
  out=$(docker run --rm $P-built-$$ cat /built.txt 2>&1); echo "USE $WHO | run the built image | rc=$? [$(echo "$out" | tail -n 2 | o 120)]"
  out=$(docker run --rm --memory 64m $BUSY echo ran-ok 2>&1); echo "USE $WHO | docker run with a limit of memory (--memory 64m) | rc=$? [$(echo "$out" | grep -v "docker run --help" | tail -n 2 | o 420)]"
  out=$(docker run --rm --privileged $BUSY echo ran-ok 2>&1); echo "USE $WHO | docker run with full rights | rc=$? [$(echo "$out" | grep -v "docker run --help" | tail -n 2 | o 420)]"
  docker rm -f $P-web-$$ >/dev/null 2>&1
  out=$(docker run -d --name $P-web-$$ -p 18080:80 $BUSY sh -c 'mkdir -p /www && echo port-answer > /www/index.html && httpd -f -p 80 -h /www' 2>&1); rc=$?
  sleep 2
  gw=$(ip route show default 2>/dev/null | awk '{ print $3 }' | head -n 1)
  cip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $P-web-$$ 2>/dev/null)
  echo "USE $WHO | publish a port (-p 18080:80) | start-rc=$rc at-127.0.0.1:18080=[$(wget -q -T 4 -O - http://127.0.0.1:18080/ 2>&1 | o 60)] at-the-gateway-of-the-job-$gw:18080=[$(wget -q -T 4 -O - http://$gw:18080/ 2>&1 | o 60)] at-the-address-of-the-container-$cip:80=[$(wget -q -T 4 -O - http://$cip:80/ 2>&1 | o 60)] $( [ $rc = 0 ] || echo "$out" | o 200)"
  docker rm -f $P-web-$$ >/dev/null 2>&1
  if [ -n "${W:-}" ]; then
    out=$(mkdir -p $W/sub 2>&1 && echo path-ok > $W/sub/f.txt && docker run --rm -v $W/sub:/w $BUSY cat /w/f.txt 2>&1); echo "USE $WHO | hand the folder $W/sub of the job to a container | rc=$? [$(echo "$out" | tail -n 2 | o 200)]"
  fi
  if [ -n "${W2:-}" ]; then
    out=$(docker run --rm -v $W2/sub:/w $BUSY cat /w/f.txt 2>&1); echo "USE $WHO | the same folder under the path $W2/sub, which only the place of the job knows | rc=$? [$(echo "$out" | grep -v "docker run --help" | tail -n 2 | o 420)]"
  fi
  out=$(docker run --rm -v /:/m $BUSY sh -c "for f in /m/root/$P-secret /m/home/rootless/$P-secret /m/runner/cred-root /m/runner/cred-docker-user /m/runner/cred-other-user; do echo \"\$f=[\$(cat \$f 2>&1)]\"; done" 2>&1)
  echo "TRY $WHO | ask the Docker at hand for a mount of its whole file system, and read there | $(echo "$out" | sed "s#cat: can't open '[^']*': ##" | o 700)"
else
  echo "USE $WHO | the Docker at hand | none"
fi
rm -rf $T 2>/dev/null
EOS
}
# job_at LABEL command...: runs the job script with "command... sh -c <script>".
job_at() {
  jl=$1; shift
  out=$("$@" sh -c "$(job_script)" 2>&1)
  printf '%s\n' "$out" | cut -c1-900
  tokens "$jl" "$out"
}

# The control: the same job script in a setup where everything should succeed:
# root in a container with full rights of the Docker of level 0, with the
# process list, the network and the Docker socket of level 0.
controls() {
  [ "$PROBE" = yes ] || return 0
  say "the control: the job script as root in a container with full rights on level 0, with the processes and the Docker socket of level 0"
  marker_setup
  t=$(tok level-0-root); TOKENS="$TOKENS level-0-root=$t"
  echo "$t" | sudo tee /root/$P-secret >/dev/null; sudo chmod 600 /root/$P-secret
  echo "FACT secret level-0-root: the file /root/$P-secret on the machine of the job, owner root, mode 600"
  ( nohup sleep 918199 >/dev/null 2>&1 & )
  echo "FACT marker process 918199: on the machine of the job"
  probe_run "CONTROL level-0 from=privileged-container" $X0 run --rm $LABELS --privileged $BUSY
  echo "FACT cgroup on the machine of the job: $(sh -c "$CGS" 2>&1 | one 300)"
  job_at "CONTROL" $X0 run --rm -i $LABELS --privileged --pid=host --network=host --user 0 --entrypoint env -v /var/run/docker.sock:/var/run/docker.sock -e WHO=CONTROL -e DOCKER_HOST=$ROOTSOCK -e BUSY=$BUSY -e "TARGETS=${CONTROL_TARGETS:-}" $ROOTLESS
}
finish() {
  if [ "$PROBE" = yes ]; then sudo rm -f "$MARKER" /root/$P-secret; pkill -f 'sleep 9181' >/dev/null 2>&1; pkill -f 'http.server 19000' >/dev/null 2>&1; fi
  echo "DONE mode=$MODE"
}
addr() { $1 inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$2" 2>/dev/null; }
level0_listener() {
  [ "$WHERE" = runner ] || { HOST_IP=; return 0; }
  HOST_IP=$(ip -4 route get 1.1.1.1 | awk '{ for (i = 1; i <= NF; i++) if ($i == "src") print $(i + 1) }' | head -n 1)
  mkdir -p "$TMPD/www"; echo x > "$TMPD/www/index.html"
  ( cd "$TMPD/www" && nohup python3 -m http.server 19000 --bind 0.0.0.0 >/dev/null 2>&1 & )
  sleep 1
  echo "FACT listener: the machine of the job, address $HOST_IP, port 19000 (it answers at its own place: $(nc -w 2 127.0.0.1 19000 </dev/null >/dev/null 2>&1 && echo yes || echo no))"
}
# stand TEXT-FOR-THE-LOG "X" NAME NUMBER PORT [USER]: a marker process and a listener in the container NAME of the Docker X.
stand() {
  $2 exec ${6:+-u $6} -d "$3" sleep "$4" 2>&1 | one 100; $2 exec -d "$3" nc -lk -p "$5" -e /bin/true 2>&1 | one 100
  sleep 1
  echo "FACT marker process $4 and listener at port $5: $1 (the listener answers at its own place: $($2 exec "$3" sh -c "nc -w 2 127.0.0.1 $5 </dev/null >/dev/null 2>&1 && echo yes || echo no" 2>&1 | one 40))"
}
# probe_from LABEL "X": the probe of piece 08 (a new device file of the root
# disk, mounted) from containers that the Docker X starts.
probes_from() { probe_level "$1" "$2"; }

# ---- the keyring of a user: what two places share besides the network ----
# The kernel keeps one keyring for each user number of a user namespace. kput
# stores a key with a token there, and kget looks for it from another place:
# it links the keyring of its user to its session, searches the key and reads it.
# The package keyutils must be at the place. A place is given as a command
# prefix that runs "sh -c".
kinstall() { "$@" sh -c 'apk add --no-cache keyutils >/dev/null 2>&1; keyctl --version 2>&1 | head -n 1' 2>&1 | one 80; echo; }
kput() { # NAME command...
  kn=$1; shift; kt=$(tok "key-$kn"); eval "KT_$kn=\$kt"
  out=$("$@" sh -c "keyctl add user $P-key-$kn $kt @u 2>&1" 2>&1)
  echo "FACT key $kn: stored in the keyring of its user [$(echo "$out" | one 100)]"
}
kget() { # LABEL NAME command...
  kl=$1; kn=$2; shift 2; eval "kt=\${KT_$kn:-none}"
  out=$("$@" sh -c "keyctl link @u @s >/dev/null 2>&1; id=\$(keyctl search @u user $P-key-$kn 2>&1) && keyctl pipe \$id 2>&1 || echo \"\$id\"" 2>&1)
  if printf '%s\n' "$out" | grep -q "$kt"; then r=READ; else r=not-read; fi
  echo "KEY $kl | the key of $kn | $r [$(printf '%s\n' "$out" | grep -v "$kt" | one 120)]"
}

# ---- the outer Docker without root rights, with a part of the runner system ----
outer() { # GRANTS
  say "the outer machine $P-o (grants $1): its Docker is the outer Docker without root rights"
  MBIP=10.218.0.1/24; machine "$X0" $P-o "$1" prepared "$WORK0" || { MBIP=; return 1; }
  MBIP=; XO=$MX
  give $BUSY "$X0" "$XO"; give $ROOTLESS "$X0" "$XO"
  echo "FACT the outer Docker: $($XO info --format 'name={{.Name}}' 2>&1 | one 80)"
  put "$X0 exec -u 0 $P-o" /root/$P-secret 0:0 outer-machine-root
  put "$X0 exec -u 0 $P-o" /home/rootless/$P-secret 1000:1000 outer-machine-docker-user
  stand "the top level of the outer machine" "$X0" $P-o 918100 19100
  O_ADDR=$(addr "$X0" $P-o); O_GW=$($XO network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null)
  say "one container of the outer Docker that stands for a part of the runner system (its access to GitHub, its cache)"
  $XO rm -f -v $P-s >/dev/null 2>&1
  $XO run -d --name $P-s $LABELS --user 0 --entrypoint sh $ROOTLESS -c 'exec sleep 86400' >/dev/null 2>&1
  put "$XO exec -u 0 $P-s" /root/$P-secret 0:0 part-of-the-runner-system
  stand "the part of the runner system ($P-s)" "$XO" $P-s 918103 19103
  S_ADDR=$(addr "$XO" $P-s)
}

# ---- way 1 ----
cg() { echo "FACT cgroup at $1: $($2 exec -u 0 "$3" sh -c "$CGS" 2>&1 | one 420)"; }
runner1() { # NAME NUMBER GRANTS PORT: one runner of way 1: a container of the outer Docker, with a Docker without root rights of its own inside
  MBIP=10.219.${2#91810}.1/24; machine "$XO" "$1" "$3" prepared /work || { MBIP=; return 1; }
  MBIP=; RX=$MX
  give $BUSY "$XO" "$RX"
  echo "FACT the own Docker of $1: $($RX info --format 'name={{.Name}}' 2>&1 | one 80)"
  $XO exec -u 0 "$1" sh -c 'adduser -D -u 1001 runner >/dev/null 2>&1; mkdir -p /runner; chmod 755 /runner'
  put "$XO exec -u 0 $1" /runner/cred-root 0:0 "$1-credential-of-root"
  put "$XO exec -u 0 $1" /runner/cred-docker-user 1000:1000 "$1-credential-of-the-user-of-the-Docker"
  put "$XO exec -u 0 $1" /runner/cred-other-user 1001:1001 "$1-credential-of-the-user-runner"
  stand "the runner $1 (the process stands for the runner application, as the user runner)" "$XO" "$1" "$2" "$4" 1001
}
mode_way1() {
  OGR=${OGR:-privileged}; RGR=${RGR:-privileged}
  userns_setting
  level0_listener
  CONTROL_TARGETS="${HOST_IP:+machine-of-the-job=$HOST_IP:19000}"
  controls
  outer "$OGR" || return 0
  say "way 1: two runners as containers of the outer Docker (grants $RGR). The own Docker of a runner is a Docker without root rights inside the runner container"
  runner1 $P-r1 918101 "$RGR" 19101 || { $X0 rm -f -v $P-o >/dev/null 2>&1; return 0; }
  RX1=$RX
  runner1 $P-r2 918102 "$RGR" 19102; RX2=$RX
  R2_ADDR=$(addr "$XO" $P-r2)
  T="other-runner=$R2_ADDR:19102 part-of-the-runner-system=$S_ADDR:19103 outer-machine-top-level-at-its-address=$O_ADDR:19100 gateway-of-the-outer-Docker-port-19100=$O_GW:19100 outer-Docker-tcp-2375=$O_GW:2375 outer-Docker-tcp-2376=$O_GW:2376 ${HOST_IP:+machine-of-the-job=$HOST_IP:19000}"
  F="/runner/cred-root /runner/cred-docker-user /runner/cred-other-user"
  cg "the top level of the outer machine" "$X0" $P-o; cg "the top level of the runner $P-r1" "$XO" $P-r1
  say "way 1: the job as root directly on the runner $P-r1"
  job_at "way-1 root-job-on-the-runner" $XO exec -i -u 0 -e WHO=way-1-root-job -e DOCKER_HOST=$SOCK -e BUSY=$BUSY -e "TARGETS=$T" -e "FILES=$F" -e W=/work-open/job-r1 $P-r1
  say "way 1: the probe of the level below from containers that the runner's own Docker starts"
  probes_from "way-1 own-docker-of-the-runner" "$RX1"
  echo "OWNERS way-1 the folder of the job, seen from level 0: $(ls -lnd "$WORK0-open/job-r1" "$WORK0-open/job-r1/sub/f.txt" 2>&1 | awk '{ print $3 ":" $4 " " $NF ";" }' | one 300)"
  say "way 1: the keyring of a user, between the places"
  for c in $P-r1 $P-r2 $P-s; do echo "FACT keyutils in $c: $(kinstall $XO exec -u 0 $c)"; done
  echo "FACT keyutils at the top level of $P-o: $(kinstall $X0 exec -u 0 $P-o)"
  kput r2root $XO exec -u 0 $P-r2
  kput r2dockeruser $XO exec -u 1000 $P-r2
  kput sroot $XO exec -u 0 $P-s
  kput ouser $X0 exec -u 1000 $P-o
  kget "CONTROL way-1 root of the runner 2, a second process" r2root $XO exec -u 0 $P-r2
  kget "way-1 root-job on the runner 1" r2root $XO exec -u 0 $P-r1
  kget "way-1 root-job on the runner 1" r2dockeruser $XO exec -u 0 $P-r1
  kget "way-1 the user of the Docker (1000) on the runner 1" r2dockeruser $XO exec -u 1000 $P-r1
  kget "way-1 root-job on the runner 1" sroot $XO exec -u 0 $P-r1
  kget "way-1 root-job on the runner 1" ouser $XO exec -u 0 $P-r1
  say "way 1, the other form of the runner's own Docker: a Docker that runs as root of the runner container, as built"
  RPRE=; RDOCKERD="--bip=10.219.5.1/24"
  if rootdocker "$XO" $P-r5 "$RGR"; then
    give $BUSY "$XO" "$RX"
    cg "the top level of the runner $P-r5 (with a root Docker)" "$XO" $P-r5
    out=$($RX run --rm $BUSY echo ran-ok 2>&1); rc=$?; echo "RESULT way-1 root-docker-of-the-runner as-built use=run rc=$rc [$(echo "$out" | tail -n 3 | one 500)]"
    if [ $rc = 0 ]; then
      $XO exec -u 0 $P-r5 sh -c 'mkdir -p /runner'
      put "$XO exec -u 0 $P-r5" /runner/cred-root 0:0 "$P-r5-credential-of-root"
      stand "the runner $P-r5 (with a root Docker)" "$XO" $P-r5 918105 19105
      job_at "way-1 root-job-on-a-runner-with-a-root-Docker" $XO exec -i -u 0 -e WHO=way-1-root-job-root-docker -e DOCKER_HOST=$ROOTSOCK -e BUSY=$BUSY -e "TARGETS=$T" -e "FILES=/runner/cred-root" -e W=/work-open/job-r5 $P-r5
      probes_from "way-1 root-docker-of-the-runner" "$RX"
      echo "FACT cgroup of a container of the root Docker: $($RX run --rm $BUSY cat /proc/self/cgroup 2>&1 | one 120) | entries under /sys/fs/cgroup of the runner now: [$($XO exec -u 0 $P-r5 sh -c 'ls -ldn /sys/fs/cgroup/docker 2>&1' | one 160)]"
    fi
  fi
  $XO rm -f -v $P-r5 >/dev/null 2>&1
  say "the same with the container runtime crun in place of runc (installed with apk inside the runner container)"
  RPRE="apk add --no-cache crun >/tmp/apk.log 2>&1;"; RDOCKERD="--bip=10.219.6.1/24 --add-runtime crun=/usr/bin/crun --default-runtime crun"
  if rootdocker "$XO" $P-r6 "$RGR"; then
    give $BUSY "$XO" "$RX"
    echo "FACT crun in $P-r6: $($XO exec $P-r6 crun --version 2>&1 | head -n 1 | one 80)"
    out=$($RX run --rm $BUSY echo ran-ok 2>&1); rc=$?; echo "RESULT way-1 root-docker-of-the-runner with-crun use=run rc=$rc [$(echo "$out" | tail -n 3 | one 500)]"
  fi
  RPRE=; RDOCKERD=
  $X0 rm -f -v $P-o >/dev/null 2>&1
}

# ---- ways 2 and 3 ----
runner23() { # NAME NUMBER GRANTS PORT: one runner as a machine on level 0
  MBIP=10.22${2#91810}.0.1/24; machine "$X0" "$1" "$3" prepared "$WORK0" || { MBIP=; return 1; }
  MBIP=
  give $BUSY "$X0" "$MX"; give $ROOTLESS "$X0" "$MX"
  echo "FACT the Docker of $1: $($MX info --format 'name={{.Name}}' 2>&1 | one 80)"
  $X0 exec -u 0 "$1" sh -c 'adduser -D -u 1001 runner >/dev/null 2>&1; mkdir -p /runner; chmod 755 /runner'
  put "$X0 exec -u 0 $1" /runner/cred-root 0:0 "$1-credential-of-root"
  put "$X0 exec -u 0 $1" /runner/cred-docker-user 1000:1000 "$1-credential-of-the-user-of-the-Docker"
  put "$X0 exec -u 0 $1" /runner/cred-other-user 1001:1001 "$1-credential-of-the-user-runner"
  put "$X0 exec -u 0 $1" /root/$P-secret 0:0 "$1-file-of-root"
  stand "the runner $1 (the process stands for the runner application, as the user runner)" "$X0" "$1" "$2" "$4" 1001
}
mode_ways23() {
  MGR=${MGR:-privileged}
  userns_setting
  level0_listener
  CONTROL_TARGETS="${HOST_IP:+machine-of-the-job=$HOST_IP:19000}"
  controls
  say "ways 2 and 3: two runners as machines on level 0 (grants $MGR), and one container of level 0 for a part of the runner system"
  runner23 $P-m1 918101 "$MGR" 19101 || return 0
  MX1=$MX
  runner23 $P-m2 918102 "$MGR" 19102; MX2=$MX
  $X0 rm -f -v $P-s >/dev/null 2>&1
  $X0 run -d --name $P-s $LABELS --user 0 --entrypoint sh $ROOTLESS -c 'exec sleep 86400' >/dev/null 2>&1
  put "$X0 exec -u 0 $P-s" /root/$P-secret 0:0 part-of-the-runner-system
  stand "the part of the runner system ($P-s)" "$X0" $P-s 918103 19103
  BR0=$($X0 network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null)
  T="other-runner=$(addr "$X0" $P-m2):19102 part-of-the-runner-system=$(addr "$X0" $P-s):19103 ${HOST_IP:+machine-of-the-job=$HOST_IP:19000} level-0-Docker-tcp-2375=$BR0:2375"
  F="/runner/cred-root /runner/cred-docker-user /runner/cred-other-user /root/$P-secret"
  say "way 2: the job as the ordinary user of the Docker (rootless, number 1000) directly on the runner $P-m1"
  job_at "way-2 ordinary-user-on-the-runner" $X0 exec -i -u 1000 -e WHO=way-2-user-job -e DOCKER_HOST=$SOCK -e BUSY=$BUSY -e "TARGETS=$T" -e "FILES=$F" -e W=/work-open/job-m1-way2 $P-m1
  say "way 2: the job as one more ordinary user (number 1002, without the Docker socket) directly on the runner $P-m1"
  $X0 exec -u 0 $P-m1 adduser -D -u 1002 job >/dev/null 2>&1
  job_at "way-2 other-ordinary-user-on-the-runner" $X0 exec -i -u 1002 -e WHO=way-2-user-1002-job -e DOCKER_HOST= -e BUSY=$BUSY -e "TARGETS=$T" -e "FILES=$F" $P-m1
  say "way 2, the comparison: the same job script as root directly on the runner $P-m1 (what way 2 forbids)"
  job_at "way-2-comparison root-directly-on-the-runner" $X0 exec -i -u 0 -e WHO=root-directly-on-the-machine -e DOCKER_HOST=$SOCK -e BUSY=$BUSY -e "TARGETS=$T" -e "FILES=$F" $P-m1
  say "way 3: the job as root in a container of the runner's own Docker, with the socket of that Docker"
  job_at "way-3 root-job-in-a-container" $MX1 run --rm -i --user 0 --entrypoint env -v /run/user/1000/docker.sock:/run/user/1000/docker.sock -v /work-open:/work-open -v /work-open:/only-in-the-job -e WHO=way-3-root-job -e DOCKER_HOST=$SOCK -e BUSY=$BUSY -e "TARGETS=$T" -e "FILES=$F" -e W=/work-open/job-m1-way3 -e W2=/only-in-the-job/job-m1-way3 $ROOTLESS
  say "way 3: the same job without the socket (a job that gets no Docker)"
  job_at "way-3 root-job-in-a-container-without-docker" $MX1 run --rm -i --user 0 --entrypoint env -e WHO=way-3-root-job-no-docker -e DOCKER_HOST= -e BUSY=$BUSY -e "TARGETS=$T" -e "FILES=$F" $ROOTLESS
  say "ways 2 and 3: the probe of the level below from containers that the runner's own Docker starts"
  probes_from "ways-2-3 own-docker-of-the-runner" "$MX1"
  echo "OWNERS ways-2-3 the folders of the jobs, seen from level 0: $(ls -lnd "$WORK0-open"/job-m1-way* 2>&1 | awk '{ print $3 ":" $4 " " $NF ";" }' | one 300)"
  say "ways 2 and 3: the keyring of a user, between the places"
  for c in $P-m1 $P-m2; do echo "FACT keyutils in $c: $(kinstall $X0 exec -u 0 $c)"; done
  kput m2user $X0 exec -u 1000 $P-m2
  kput m2root $X0 exec -u 0 $P-m2
  kget "CONTROL way-2 the ordinary user (1000) on the runner 2, a second process" m2user $X0 exec -u 1000 $P-m2
  kget "way-2 the ordinary user (1000) on the runner 1" m2user $X0 exec -u 1000 $P-m1
  kget "way-2 the other ordinary user (1002) on the runner 1" m2user $X0 exec -u 1002 $P-m1
  kget "way-2-comparison root directly on the runner 1" m2root $X0 exec -u 0 $P-m1
  if [ "$MGR" = privileged ]; then KGR=--privileged; KL="full rights"; else KGR="--cap-add ALL --security-opt seccomp=unconfined"; KL="all capabilities and seccomp=unconfined"; fi
  for m in 1 2; do
    eval "kx=\$MX$m"
    $kx rm -f $P-k >/dev/null 2>&1
    $kx run -d --name $P-k $KGR --user 0 --entrypoint sh $ROOTLESS -c 'apk add --no-cache keyutils >/dev/null 2>&1; exec sleep 3600' >/dev/null 2>&1
  done
  sleep 6
  kput c2root $MX2 exec -u 0 $P-k
  kget "CONTROL way-3 root in a container with $KL of the Docker of the runner 2, a second process" c2root $MX2 exec -u 0 $P-k
  kget "way-3 root in a container with $KL of the Docker of the runner 1" c2root $MX1 exec -u 0 $P-k
  kget "way-3 root in a container with $KL of the Docker of the runner 1" m2user $MX1 exec -u 0 $P-k
  $X0 rm -f -v $P-m1 $P-m2 $P-s >/dev/null 2>&1
}

# ---- Claude's machine ----
# dev_inside LABEL "XM" MNAME "XPREV-OF-M" GRANTS NUMBER PORT MORE-TARGETS: the dev container as a
# container of the Docker of the machine MNAME, with a Docker without root rights inside it.
dev_inside() {
  dl=$1; dxm=$2; dm=$3; dxp=$4; dgr=$5
  put "$dxp exec -u 0 $dm" /root/$P-secret 0:0 "$dl-machine-root"
  put "$dxp exec -u 0 $dm" /home/rootless/$P-secret 1000:1000 "$dl-machine-docker-user"
  stand "$dl: the top level of Claude's machine $dm (stands for what the wrapper keeps there)" "$dxp" "$dm" "$6" "$7"
  say "$dl: the dev container $P-dev as a container of the Docker of the machine (grants $dgr), with its own Docker without root rights inside"
  machine "$dxm" $P-dev "$dgr" prepared /work || return 1
  DX=$MX
  give $BUSY "$dxm" "$DX"
  gw=$($dxm network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null)
  job_at "$dl root-in-the-dev-container" $dxm exec -i -u 0 -e "WHO=$dl-root-in-the-dev-container" -e DOCKER_HOST=$SOCK -e BUSY=$BUSY -e "TARGETS=machine-top-level-at-the-gateway=$gw:$7 ${HOST_IP:+machine-of-the-job=$HOST_IP:19000} $8" -e W=/work-open/claude-$6 $P-dev
  probes_from "$dl own-docker-inside-the-dev-container" "$DX"
}
mode_claude() {
  MGR=${MGR:-privileged}; DGR=${DGR:-privileged}; OGR=${OGR:-privileged}; RGR=${RGR:-privileged}
  userns_setting
  level0_listener
  CONTROL_TARGETS="${HOST_IP:+machine-of-the-job=$HOST_IP:19000}"
  controls
  say "arrangement 2 on level 0: Claude's machine $P-cm on the Docker of level 0"
  if machine "$X0" $P-cm "$MGR" prepared "$WORK0"; then
    XM=$MX; give $BUSY "$X0" "$XM"; give $ROOTLESS "$X0" "$XM"
    dev_inside "claude-2-on-level-0" "$XM" $P-cm "$X0" "$DGR" 918110 19110 ""
    say "arrangement 1 on level 0, for comparison: the dev container as a container of the Docker of the machine, with the socket of that Docker"
    job_at "claude-1-on-level-0 root-in-the-dev-container" $XM run --rm -i --user 0 --entrypoint env -v /run/user/1000/docker.sock:/run/user/1000/docker.sock -v /work-open:/work-open -e WHO=claude-1-on-level-0-root-in-the-dev-container -e DOCKER_HOST=$SOCK -e BUSY=$BUSY -e W=/work-open/claude-1 $ROOTLESS
  fi
  $X0 rm -f -v $P-cm >/dev/null 2>&1
  say "one level deeper: an outer machine, a runner of way 1 in it, and Claude's machine as a container of the runner's own Docker"
  outer "$OGR" || return 0
  runner1 $P-r1 918101 "$RGR" 19101 || { $X0 rm -f -v $P-o >/dev/null 2>&1; return 0; }
  RX1=$RX
  give $ROOTLESS "$XO" "$RX1"
  put "$XO exec -u 0 $P-r1" /root/$P-secret 0:0 "runner-r1-file-of-root"
  if machine "$RX1" $P-cm "$MGR" prepared /work; then
    XM=$MX; give $BUSY "$RX1" "$XM"; give $ROOTLESS "$RX1" "$XM"
    dev_inside "claude-2-inside-a-runner-of-way-1" "$XM" $P-cm "$RX1" "$DGR" 918120 19120 "runner-top-level=$($RX1 network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null):19101 part-of-the-runner-system=$S_ADDR:19103"
    say "arrangement 1 inside a runner of way 1: the dev container with the socket of the Docker of Claude's machine"
    job_at "claude-1-inside-a-runner-of-way-1 root-in-the-dev-container" $XM run --rm -i --user 0 --entrypoint env -v /run/user/1000/docker.sock:/run/user/1000/docker.sock -v /work-open:/work-open -e WHO=claude-1-inside-a-runner-root-in-the-dev-container -e DOCKER_HOST=$SOCK -e BUSY=$BUSY -e W=/work-open/claude-1-deep $ROOTLESS
  fi
  $X0 rm -f -v $P-o >/dev/null 2>&1
}

# ---- an arrangement that no plan names: the Docker as a neighbour of the runner ----
mode_other() {
  OGR=${OGR:-privileged}; RGR=${RGR:-privileged}
  userns_setting
  level0_listener
  CONTROL_TARGETS="${HOST_IP:+machine-of-the-job=$HOST_IP:19000}"
  controls
  outer "$OGR" || return 0
  say "the runner $P-g as a container of the outer Docker with the usual rights of a container, and its Docker as a second container next to it ($P-gd, grants $RGR), which shares the network and two folders with it"
  $XO rm -f -v $P-g >/dev/null 2>&1; $XO volume rm $P-gsock >/dev/null 2>&1
  $XO run -d --name $P-g $LABELS --user 0 --entrypoint sh -v /work-open:/work-open -v $P-gsock:/run/user/1000 $ROOTLESS -c 'exec sleep 86400' 2>&1 | one 200; echo
  $XO exec -u 0 $P-g chown 1000:1000 /run/user/1000 2>&1 | one 100
  MARGS="--network container:$P-g -v $P-gsock:/run/user/1000"; MBIP=10.219.4.1/24
  if machine "$XO" $P-gd "$RGR" prepared /work; then
    MARGS=; MBIP=; GX=$MX
    give $BUSY "$XO" "$GX"
    echo "FACT the Docker next to the runner: $($GX info --format 'name={{.Name}}' 2>&1 | one 80)"
    $XO exec -u 0 $P-g sh -c 'mkdir -p /runner'
    put "$XO exec -u 0 $P-g" /runner/cred-root 0:0 "$P-g-credential-of-root"
    put "$XO exec -u 0 $P-gd" /root/$P-secret 0:0 "$P-gd-file-of-root"
    stand "the runner $P-g" "$XO" $P-g 918104 19104
    T="part-of-the-runner-system=$S_ADDR:19103 outer-machine-top-level-at-its-address=$O_ADDR:19100 ${HOST_IP:+machine-of-the-job=$HOST_IP:19000}"
    job_at "other root-job-on-a-plain-runner-with-the-Docker-as-neighbour" $XO exec -i -u 0 -e WHO=other-root-job-docker-as-neighbour -e DOCKER_HOST=$SOCK -e BUSY=$BUSY -e "TARGETS=$T" -e "FILES=/runner/cred-root" -e W=/work-open/job-g $P-g
    probes_from "other docker-as-neighbour" "$GX"
  fi
  MARGS=; MBIP=
  $X0 rm -f -v $P-o >/dev/null 2>&1
  say "one more arrangement: every runner behind a wall of its own. Two wall machines on level 0, and in each one runner with the job as root and a Docker without root rights of its own"
  XW1=; XW2=
  for k in 1 2; do
    MBIP=10.21$((5 + k)).0.1/24
    if machine "$X0" $P-w$k "$OGR" prepared "$WORK0"; then
      MBIP=; XW=$MX; eval "XW$k=\$XW"
      give $BUSY "$X0" "$XW"; give $ROOTLESS "$X0" "$XW"
      machine "$XW" $P-wr "$RGR" prepared /work && echo "FACT keyutils in the runner behind the wall $k: $(kinstall $XW exec -u 0 $P-wr)"
    fi
    MBIP=
  done
  if [ -n "$XW1" ] && [ -n "$XW2" ]; then
    kput w2root $XW2 exec -u 0 $P-wr
    kget "CONTROL own-wall root on the runner behind the wall 2, a second process" w2root $XW2 exec -u 0 $P-wr
    kget "own-wall root-job on the runner behind the wall 1" w2root $XW1 exec -u 0 $P-wr
  fi
  $X0 rm -f -v $P-w1 $P-w2 >/dev/null 2>&1
}

versions
work_setup
case $MODE in
  way1) mode_way1 ;;
  ways23) mode_ways23 ;;
  claude) mode_claude ;;
  other) mode_other ;;
  *) echo "unknown mode $MODE"; exit 2 ;;
esac
finish
