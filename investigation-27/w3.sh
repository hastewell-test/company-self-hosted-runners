#!/usr/bin/env bash
# investigation test 27, part W3.
# A rootless Docker daemon directly INSIDE the dev container, started so that it
# stays up. Then the use of the inner Docker and the probe.
#
# The dev container is the base dev container of the tests. It is started in
# three ways: with --privileged, with only the smaller grants that the rootless
# image describes (seccomp and AppArmor off, unmasked system paths, the device
# /dev/net/tun), and with no grant. Docker and its rootless extras come as the
# static packages of the makers. The daemon is started by "docker exec -d" as
# the user of the dev container, so it stays up as long as the container lives.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
DOCKER_STATIC=${DOCKER_STATIC:-29.10.2}
show_versions
marker_setup
docker pull -q "$DEV_IMAGE" >/dev/null; docker pull -q "$SMALL_IMAGE" >/dev/null
echo "image: $(show_image "$DEV_IMAGE")"
chmod 777 "$WORK_ROOT"; seed_work "$WORK_ROOT"; chmod 666 "$WORK_ROOT"/* 2>/dev/null

DL="$INV_ROOT/docker-static"; mkdir -p "$DL"
for f in docker-$DOCKER_STATIC.tgz docker-rootless-extras-$DOCKER_STATIC.tgz; do
  curl -fsSL -o "$DL/$f" "https://download.docker.com/linux/static/stable/x86_64/$f" || { echo "RESULT W3 download of $f FAILED"; exit 0; }
  echo "static package: $f sha256=$(sha256sum "$DL/$f" | cut -d' ' -f1)"
done

GRANTS_SMALL=( --security-opt seccomp=unconfined --security-opt apparmor=unconfined --security-opt systempaths=unconfined --device /dev/net/tun )
U=vscode
XDG=/tmp/xdg-$U
SOCK="unix://$XDG/docker.sock"

# w3 <tag> <docker run args for the dev container...>
w3() {
  local tag=$1; shift
  local c="inv27-w3-$tag" s
  log "W3 [$tag]: dev container with ($*)"
  docker rm -fv "$c" >/dev/null 2>&1 || true
  if ! docker run -d --init --name "$c" -v "$WORK_ROOT:/work" -v "$DL:/dl:ro" -v /home/$U/.local/share/docker "$@" "$DEV_IMAGE" sleep infinity >"$INV_ROOT/w3-$tag.err" 2>&1; then
    echo "RESULT W3-$tag start-of-the-dev-container=FAILED | $(tail -n 3 "$INV_ROOT/w3-$tag.err" | tr '\n' ' ' | cut -c1-400)"; return
  fi
  # What root of the dev container prepares: the programs, the tools for the
  # user numbers, and the ranges of user numbers of the user.
  docker exec -u root "$c" sh -c '
    set -e
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq >/dev/null 2>&1
    apt-get install -y -qq uidmap iproute2 iptables slirp4netns fuse-overlayfs kmod >/dev/null 2>&1
    tar -xzf /dl/docker-'"$DOCKER_STATIC"'.tgz -C /usr/local/bin --strip-components=1
    tar -xzf /dl/docker-rootless-extras-'"$DOCKER_STATIC"'.tgz -C /usr/local/bin --strip-components=1
    grep -q "^'"$U"':" /etc/subuid || echo "'"$U"':100000:65536" >> /etc/subuid
    grep -q "^'"$U"':" /etc/subgid || echo "'"$U"':100000:65536" >> /etc/subgid
    mkdir -p /home/'"$U"'/.local/share/docker && chown -R '"$U"': /home/'"$U"'/.local
  ' >"$INV_ROOT/w3-$tag.prep" 2>&1 || { echo "RESULT W3-$tag preparation=FAILED | $(tail -n 3 "$INV_ROOT/w3-$tag.prep" | tr '\n' ' ' | cut -c1-300)"; docker rm -fv "$c" >/dev/null 2>&1; return; }
  echo "inside: $(docker exec -u $U "$c" sh -c 'id; grep -H . /etc/subuid /etc/subgid | tr "\n" " "; dockerd --version; rootlesskit --version' 2>&1 | tr '\n' ' ' | cut -c1-500)"
  echo "inside: user namespaces for a plain user: $(docker exec -u $U "$c" sh -c 'unshare -U true 2>&1 && echo allowed' | tr '\n' ' ' | cut -c1-200)"
  s=$(now)
  # The start that stays up: a detached process of the dev container, not tied to this step.
  docker exec -d -u $U -e XDG_RUNTIME_DIR=$XDG -e HOME=/home/$U "$c" sh -c "mkdir -p $XDG && exec dockerd-rootless.sh >/tmp/dockerd-rootless.log 2>&1"
  local din=( docker exec -u $U -e DOCKER_HOST=$SOCK "$c" docker )
  local ready=no i
  for i in $(seq 1 180); do
    if "${din[@]}" info >/dev/null 2>&1; then ready=yes; break; fi
    # the start program has ended: no need to wait longer
    if [ "$i" -gt 6 ] && ! docker exec "$c" pgrep -f 'rootlesskit|dockerd' >/dev/null 2>&1; then break; fi
    sleep 0.5
  done
  if [ "$ready" = yes ]; then echo "RESULT W3-$tag inner-ready after $(elapsed "$s")s"; else
    echo "RESULT W3-$tag inner-ready=NO after $(elapsed "$s")s | start program still runs: $(docker exec "$c" pgrep -f 'rootlesskit|dockerd' >/dev/null 2>&1 && echo yes || echo no)"
    echo "  log of the start, last lines:"; docker exec "$c" sh -c 'grep -v "^+ " /tmp/dockerd-rootless.log | tail -n 8' 2>&1 | cut -c1-500 | sed 's/^/    | /'
    docker rm -fv "$c" >/dev/null 2>&1; return
  fi
  echo "RESULT W3-$tag inner-engine: $("${din[@]}" info --format 'engine={{.ServerVersion}} storage-driver={{.Driver}} cgroup=v{{.CgroupVersion}}/{{.CgroupDriver}} security={{json .SecurityOptions}} root-dir={{.DockerRootDir}}' 2>&1 | cut -c1-500)"
  docker save "$SMALL_IMAGE" | docker exec -i -u $U -e DOCKER_HOST=$SOCK "$c" docker load >/dev/null 2>&1 || true
  inner_use "W3-$tag" /work "${din[@]}"
  echo "RESULT W3-$tag owners in the working folder, seen on the machine of the job: $(ls -ln "$WORK_ROOT" | tail -n +2 | awk '{print $3":"$4" "$9}' | tr '\n' ' ')"
  # Does the daemon stay up? Look again after a pause, from a new docker exec.
  sleep 20
  echo "RESULT W3-$tag still-up after 20 more seconds: $("${din[@]}" info --format '{{.ServerVersion}}' 2>&1 | head -1) | processes: $(docker exec "$c" ps -eo user,args | grep -cE 'rootlesskit|dockerd' )"
  log "W3 [$tag]: the probe"
  probe "W3-$tag root-of-the-dev-container" docker exec -u root "$c"
  probe "W3-$tag inner-privileged-container" "${din[@]}" run --rm --privileged "$SMALL_IMAGE"
  docker rm -fv "$c" >/dev/null 2>&1 || true
  sudo rm -f "$WORK_ROOT"/from-inner-* 2>/dev/null
}

w3 privileged --privileged
w3 smaller-grants "${GRANTS_SMALL[@]}"
w3 smaller-grants-plus-SYS_ADMIN "${GRANTS_SMALL[@]}" --cap-add SYS_ADMIN
w3 no-grant

log "the kernel setting for unprivileged user namespaces, and a retry after relaxing it"
RELAXED=no
if [ "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns 2>/dev/null || echo 0)" = "1" ]; then
  sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0 >/dev/null 2>&1 && RELAXED=yes
fi
echo "RESULT W3 relaxed-the-userns-setting=$RELAXED"
if [ "$RELAXED" = yes ]; then
  w3 smaller-grants-after-relaxing "${GRANTS_SMALL[@]}"
  w3 smaller-grants-plus-SYS_ADMIN-after-relaxing "${GRANTS_SMALL[@]}" --cap-add SYS_ADMIN
  w3 privileged-after-relaxing --privileged
fi
echo "W3 done"
