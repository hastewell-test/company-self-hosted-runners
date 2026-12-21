#!/usr/bin/env bash
# investigation test 27, part T29 (the runtime gVisor).
# gVisor is installed in the job. Then the dev container runs with this
# runtime, with its own Docker inside. The test shows whether that works on a
# runner of GitHub, whether the machine of the job stays out of reach from
# inside, and whether Claude Code and a usual dev container image run on the
# kernel of gVisor. T29_SESSION=yes also runs one short session of Claude Code.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
DOCKER_STATIC=${DOCKER_STATIC:-29.10.2}
GVISOR_RELEASE=${GVISOR_RELEASE:-20261214}
GVISOR_SHA512=0017f87e94d855d103158a2d506933ba9ea047010d3edeaba5c8e93a6813a18c5fdb0e9e6c98b9605d8e8377244a121a9937eb0aec4154b4fa6d3c3bef6c51fb
USUAL_IMAGE=${USUAL_IMAGE:-mcr.microsoft.com/devcontainers/base:ubuntu-24.04}
show_versions
marker_setup
[ "${T29_SESSION:-no}" = yes ] && need_credential CLAUDE_CODE_OAUTH_TOKEN
BIN=$(fetch_claude linux-x64) || exit 1
docker pull -q "$DEV_IMAGE" >/dev/null; docker pull -q "$SMALL_IMAGE" >/dev/null
echo "image: $(show_image "$DEV_IMAGE")"
chmod 777 "$WORK_ROOT"; seed_work "$WORK_ROOT"; chmod 666 "$WORK_ROOT"/* 2>/dev/null
DL="$INV_ROOT/docker-static"; mkdir -p "$DL"
f=docker-$DOCKER_STATIC.tgz
curl -fsSL -o "$DL/$f" "https://download.docker.com/linux/static/stable/x86_64/$f" || { echo "RESULT T29 download of $f FAILED"; exit 0; }
echo "static package: $f sha256=$(sha256sum "$DL/$f" | cut -d' ' -f1)"

log "T29 install gVisor (the package of the release $GVISOR_RELEASE, checked against the fixed checksum)"
G="$INV_ROOT/gvisor"; mkdir -p "$G"
URL=https://storage.googleapis.com/gvisor/releases/release/$GVISOR_RELEASE/x86_64
s=$(now)
command -v zstd >/dev/null 2>&1 || sudo apt-get install -y -qq zstd >/dev/null 2>&1
curl -fsSL -o "$G/gvisor.tar.zstd" "$URL/gvisor.tar.zstd" || { echo "RESULT T29 download of gVisor FAILED"; exit 0; }
echo "$GVISOR_SHA512  $G/gvisor.tar.zstd" | sha512sum -c - >/dev/null 2>&1 || { echo "RESULT T29 the checksum of the gVisor package does NOT match; it is not installed"; exit 0; }
echo "the checksum of the gVisor package matches | size: $(du -h "$G/gvisor.tar.zstd" | cut -f1) | holds: $(tar --zstd -tf "$G/gvisor.tar.zstd" | head -8 | tr '\n' ' ')"
sudo tar --zstd -xf "$G/gvisor.tar.zstd" -C /usr/local/bin
echo "gVisor: $(runsc --version 2>&1 | tr '\n' ' ')"
sudo /usr/local/bin/runsc install -- --net-raw --allow-packet-socket-write 2>&1 | sed 's/^/    | /'
sudo systemctl restart docker 2>/dev/null || sudo pkill -HUP -x dockerd
for i in $(seq 1 40); do docker info >/dev/null 2>&1 && break; sleep 0.5; done
echo "RESULT T29 install and restart of Docker: seconds=$(elapsed "$s") | the entry in the settings of Docker: $(sudo jq -c '.runtimes' /etc/docker/daemon.json 2>&1 | cut -c1-300)"
echo "RESULT T29 docker-knows-the-runtime: $(docker info --format '{{range $k, $v := .Runtimes}}{{$k}} {{end}}' 2>&1)"

log "T29 a first small container with the runtime runsc"
out=$(docker run --rm --runtime=runsc "$SMALL_IMAGE" sh -c 'uname -srm; dmesg | head -n 3' 2>&1); rc=$?
echo "RESULT T29 small-container rc=$rc | $(echo "$out" | tr '\n' ' ' | cut -c1-400)"
[ $rc -eq 0 ] || { echo "the runtime does not start a container on this runner; the test ends here"; exit 0; }

log "T29 the dev container with the runtime runsc, with its own Docker inside"
C=inv27-gv
docker rm -fv "$C" >/dev/null 2>&1 || true
if ! docker run -d --name "$C" --runtime=runsc --cap-add all --security-opt seccomp=unconfined \
    -v "$WORK_ROOT:/work" -v "$DL:/dl:ro" -v "$BIN_ROOT/linux-x64:/opt/claude:ro" "$DEV_IMAGE" tail -f /dev/null >"$INV_ROOT/t29-run.err" 2>&1; then
  echo "RESULT T29 start-of-the-dev-container=FAILED | $(tail -n 4 "$INV_ROOT/t29-run.err" | tr '\n' ' ' | cut -c1-500)"; exit 0
fi
echo "RESULT T29 dev container started, runtime: $(docker inspect -f '{{.HostConfig.Runtime}}' "$C") | kernel seen inside: $(docker exec "$C" uname -srm) | $(docker exec "$C" sh -c 'dmesg 2>/dev/null | head -n 1')"
s=$(now)
docker exec -u root "$C" sh -c '
  set -e
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq >/dev/null 2>&1
  apt-get install -y -qq iptables iproute2 kmod >/dev/null 2>&1
  tar -xzf /dl/docker-'"$DOCKER_STATIC"'.tgz -C /usr/local/bin --strip-components=1
  groupadd -f docker && usermod -aG docker vscode
' >"$INV_ROOT/t29-prep.out" 2>&1; rc=$?
echo "RESULT T29 preparation inside (apt-get, the programs of Docker): rc=$rc seconds=$(elapsed "$s") | $(tail -n 2 "$INV_ROOT/t29-prep.out" | tr '\n' ' ' | cut -c1-300)"
[ $rc -eq 0 ] || { docker rm -fv "$C" >/dev/null 2>&1; exit 0; }

# The start of the inner daemon follows the reference script of the makers of
# gVisor: a tmpfs at /var/lib/docker, two network rules by hand, no iptables of Docker.
s=$(now)
docker exec -d -u root "$C" sh -c '
  exec >/tmp/dockerd.log 2>&1
  mkdir -p /var/lib/docker && mount -t tmpfs -o size=6G tmpfs /var/lib/docker
  dev=$(ip route show default | sed "s/.*\sdev\s\(\S*\)\s.*$/\1/")
  addr=$(ip addr show dev "$dev" | grep -w inet | sed "s/^\s*inet\s\(\S*\)\/.*$/\1/")
  mtu=$(ip -o link show dev "$dev" | sed -n "s/.*mtu \([0-9]*\).*/\1/p")
  IPT=iptables; command -v iptables-legacy >/dev/null 2>&1 && IPT=iptables-legacy
  echo 1 > /proc/sys/net/ipv4/ip_forward
  $IPT -t nat -A POSTROUTING -o "$dev" -j SNAT --to-source "$addr" -p tcp
  $IPT -t nat -A POSTROUTING -o "$dev" -j SNAT --to-source "$addr" -p udp
  echo "network: dev=$dev addr=$addr mtu=$mtu iptables=$IPT"
  exec dockerd --group vscode --iptables=false --ip6tables=false ${mtu:+--mtu=$mtu}
'
DIN=( docker exec "$C" docker )
if wait_inner 90 "${DIN[@]}"; then echo "RESULT T29 inner-docker-ready after $(elapsed "$s")s"; else
  echo "RESULT T29 inner-docker-ready=NO within 90s"
  echo "  log of the inner daemon (last lines):"; docker exec "$C" sh -c 'tail -n 12 /tmp/dockerd.log' 2>&1 | cut -c1-400 | sed 's/^/    | /'
  INNER=no
fi
if [ "${INNER:-yes}" = yes ]; then
  echo "RESULT T29 inner-engine: $("${DIN[@]}" info --format 'engine={{.ServerVersion}} storage-driver={{.Driver}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} security={{json .SecurityOptions}}' 2>&1 | cut -c1-400) | $(docker exec "$C" sh -c 'head -n 1 /tmp/dockerd.log')"
  docker save "$SMALL_IMAGE" | docker exec -i "$C" docker load >/dev/null 2>&1 || true
  inner_use "T29" /work "${DIN[@]}"
  echo "RESULT T29 the published port 18080, asked from the dev container: $(docker exec "$C" curl -s -m 5 http://127.0.0.1:18080/ 2>&1 | head -c 100 || true) (rc=$?)"
  "${DIN[@]}" run -d --name inv27-web-host --network=host "$SMALL_IMAGE" sh -c 'mkdir -p /www && echo host-network-answer > /www/index.html && httpd -f -p 18081 -h /www' >/dev/null 2>&1
  sleep 2
  echo "RESULT T29 an inner container with --network=host on port 18081, asked from the dev container: $(docker exec "$C" curl -s -m 5 http://127.0.0.1:18081/ 2>&1 | head -c 100)"
  out=$("${DIN[@]}" run --rm "$SMALL_IMAGE" sh -c 'wget -q -T 10 -O /dev/null https://download.docker.com/ && echo reached' 2>&1); echo "RESULT T29 the outside is reached from an inner container: $(echo "$out" | tail -n 1 | cut -c1-200)"
  s=$(now); out=$(timeout 420 "${DIN[@]}" pull -q "$USUAL_IMAGE" 2>&1); rc=$?
  echo "RESULT T29 pull of a usual dev container image inside ($USUAL_IMAGE): rc=$rc seconds=$(elapsed "$s") | $(echo "$out" | tail -n 1 | cut -c1-200)"
  out=$("${DIN[@]}" run --rm "$USUAL_IMAGE" sh -c '. /etc/os-release; echo "$PRETTY_NAME as $(id -un)"' 2>&1); echo "RESULT T29 run of the usual image inside: rc=$? | $(echo "$out" | tail -n 1 | cut -c1-200)"
  echo "memory of the machine of the job after the pull (MB): $(free -m | awk '/^Mem:/{print "used=" $3 " free=" $4 " cache=" $6}')"
fi

log "T29 does the sandbox hold? the marker file of the machine of the job must stay out of reach"
probe "T29 root-of-the-dev-container" docker exec -u root "$C"
[ "${INNER:-yes}" = yes ] && probe "T29 inner-privileged-container" "${DIN[@]}" run --rm --privileged "$SMALL_IMAGE"

log "T29 Claude Code on the kernel of gVisor"
export CC_BIN=/opt/claude/claude
s=$(now); out=$(docker exec -u vscode -w /work "$C" $CC_BIN --version 2>&1); rc=$?
echo "RESULT T29 version of Claude Code inside: rc=$rc seconds=$(elapsed "$s") | $(echo "$out" | tr '\n' ' ' | cut -c1-300)"
s=$(now); docker exec -u vscode -w /work "$C" $CC_BIN --version >/dev/null 2>&1; echo "RESULT T29 version, second start: seconds=$(elapsed "$s")"
# The user vscode was added to the group docker inside. The outer Docker starts
# "docker exec -u vscode" with the groups that it reads itself from the image.
echo "groups of vscode in a 'docker exec -u vscode': $(docker exec -u vscode "$C" id -Gn) | groups of vscode in the file inside: $(docker exec "$C" sh -c 'id -Gn vscode') | the socket of the inner Docker: $(docker exec "$C" sh -c 'ls -ln /var/run/docker.sock | cut -d" " -f1,3,4')"
echo "a file made inside at /made-inside, looked for with 'docker cp' from the outside: $(docker exec -u root "$C" sh -c 'echo x > /made-inside'; docker cp "$C:/made-inside" "$INV_ROOT/made-inside" 2>&1 | tr '\n' ' ' | cut -c1-200; [ -s "$INV_ROOT/made-inside" ] && echo found || echo not-found)"
echo "sudo of the user vscode in a 'docker exec -u vscode': $(docker exec -u vscode "$C" sudo -n id -u 2>&1 | tr '\n' ' ' | cut -c1-200)"
echo "the inner Docker as the user vscode (the socket belongs to the group vscode): $(docker exec -u vscode "$C" docker version --format '{{.Server.Version}}' 2>&1 | tr '\n' ' ' | cut -c1-200)"
if [ "${T29_SESSION:-no}" = yes ]; then
  cc "T29 session" "$C" vscode -p 'Use the Bash tool once to run exactly this command: uname -r; docker run --rm busybox echo inner-ok-$((6*7)) . Then reply with one line that holds the output of the command.' "${OPTS[@]}" --allowedTools Bash
fi
docker rm -fv "$C" >/dev/null 2>&1 || true
echo "T29 done"
