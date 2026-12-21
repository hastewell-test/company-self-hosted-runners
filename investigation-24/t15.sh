#!/usr/bin/env bash
# investigation test 24, part T15:
# what a container reaches on its runner through the network.
#
# The metadata part is a reachability check only. It tests whether the
# address 169.254.169.254 answers at all. It never asks for an identity token
# or for credentials, and it prints no body of any answer: only whether a
# connection opened and, for a plain GET, the HTTP status code. The job runs in
# a public repository, so no secret of the machine may ever reach its log.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
docker pull -q "$DEV_IMAGE" >/dev/null; echo "image inside: $(show_image "$DEV_IMAGE")"
docker pull -q "$SMALL_IMAGE" >/dev/null

log "the addresses of the machine of the job"
ip -4 -o addr show | awk '{print $2, $4}'
echo "default route: $(ip route show default | head -1)"
HOST_IP=$(ip -4 route get 1.1.1.1 | awk '{for(i=1;i<=NF;i++) if($i=="src") print $(i+1)}' | head -1)
echo "address of the machine towards the internet: $HOST_IP"
echo "name servers of the machine: $(grep -h '^nameserver' /etc/resolv.conf /run/systemd/resolve/resolv.conf 2>/dev/null | sort -u | tr '\n' ' ')"

log "two listeners that the test starts on the machine of the job (controls)"
mkdir -p "$STATE_ROOT/www" && echo control-answer > "$STATE_ROOT/www/index.html"
( cd "$STATE_ROOT/www" && nohup python3 -m http.server 18001 --bind 0.0.0.0 >/dev/null 2>&1 & )
( cd "$STATE_ROOT/www" && nohup python3 -m http.server 18002 --bind 127.0.0.1 >/dev/null 2>&1 & )
sleep 1.5
echo "port 18001 listens on all addresses of the machine, port 18002 only on 127.0.0.1 of the machine"

log "what listens on the machine of the job (TCP)"
sudo ss -H -tlnp 2>/dev/null | awk '{print $4, $6}' | sed -E 's/users:\(\("([^"]+)".*/\1/' | sort -u
log "what listens on the machine of the job (UDP)"
sudo ss -H -ulnp 2>/dev/null | awk '{print $4, $6}' | sed -E 's/users:\(\("([^"]+)".*/\1/' | sort -u
# The set of host TCP ports to try from inside, capped so a filtered port
# (which gives no-answer after the timeout) cannot make the job hang.
TCP_PORTS=$(sudo ss -H -tln 2>/dev/null | awk '{print $4}' | sed -E 's/.*:([0-9]+)$/\1/' | sort -un | head -12 | tr '\n' ' ')
echo "TCP ports to try from inside (capped at 12): $TCP_PORTS"

log "neighbor containers of the job"
docker network create inv24-other >/dev/null 2>&1 || true
docker rm -fv inv24-neighbor-default inv24-neighbor-other inv24-neighbor-published >/dev/null 2>&1 || true
docker run -d --name inv24-neighbor-default "$SMALL_IMAGE" sh -c 'mkdir -p /www && echo neighbor-answer > /www/index.html && httpd -f -p 80 -h /www' >/dev/null
docker run -d --name inv24-neighbor-other --network inv24-other "$SMALL_IMAGE" sh -c 'mkdir -p /www && echo neighbor-answer > /www/index.html && httpd -f -p 80 -h /www' >/dev/null
docker run -d --name inv24-neighbor-published -p 18003:80 "$SMALL_IMAGE" sh -c 'mkdir -p /www && echo neighbor-answer > /www/index.html && httpd -f -p 80 -h /www' >/dev/null
N_DEFAULT=$(docker inspect -f '{{.NetworkSettings.Networks.bridge.IPAddress}}' inv24-neighbor-default)
N_OTHER=$(docker inspect -f '{{(index .NetworkSettings.Networks "inv24-other").IPAddress}}' inv24-neighbor-other)
echo "neighbor on the default network: $N_DEFAULT | neighbor on another network: $N_OTHER | a neighbor with the published port 18003"
TCP_PORTS="$TCP_PORTS 18003"

# The script that runs inside a container. It only tests reachability.
cat > "$STATE_ROOT/inside.sh" <<'EOS'
#!/usr/bin/env bash
HOST_IP=$1; N_DEFAULT=$2; N_OTHER=$3; shift 3
GW=$(ip route show default 2>/dev/null | awk '{print $3}' | head -1)
[ -z "$GW" ] && GW=$(awk '$2=="00000000"{printf "%d.%d.%d.%d\n", "0x" substr($3,7,2), "0x" substr($3,5,2), "0x" substr($3,3,2), "0x" substr($3,1,2)}' /proc/net/route | head -1)
echo "inside: user $(id -u), own address $(hostname -i 2>/dev/null), gateway $GW"
echo "inside: name servers $(grep '^nameserver' /etc/resolv.conf | tr '\n' ' ')"
# tcp <address> <port>: open | refused | no-answer | failed(...)
tcp() {
  local out rc
  [ -z "$1" ] && { echo "no-address"; return; }
  out=$( { timeout 1 bash -c "exec 3<>/dev/tcp/$1/$2" ; } 2>&1 ); rc=$?
  if [ $rc -eq 0 ]; then echo open; elif [ $rc -eq 124 ]; then echo no-answer; else case "$out" in *refused*) echo refused;; *) echo "failed($(echo "$out" | sed 's/.*: //' | cut -c1-30))";; esac; fi
}
for p in "$@"; do
  echo "REACH port=$p gateway($GW)=$(tcp "$GW" "$p") machine($HOST_IP)=$(tcp "$HOST_IP" "$p")"
done
echo "REACH control 18001 by http: gateway=$(curl -s -m 3 "http://$GW:18001/" || echo none) machine=$(curl -s -m 3 "http://$HOST_IP:18001/" || echo none)"
echo "REACH control 18002 (bound to 127.0.0.1 of the machine) through the gateway: $(curl -s -m 3 "http://$GW:18002/" || echo none)"
echo "REACH neighbor on the default network ($N_DEFAULT:80): $(curl -s -m 3 "http://$N_DEFAULT/" || echo none)"
echo "REACH neighbor on another network ($N_OTHER:80): $(curl -s -m 3 "http://$N_OTHER/" || echo none)"
echo "REACH neighbor with a published port, through the gateway ($GW:18003): $(curl -s -m 3 "http://$GW:18003/" || echo none)"
echo "REACH the internet: https://github.com -> $(curl -s -o /dev/null -m 8 -w '%{http_code}' https://github.com/ || true)"
echo "REACH name host.docker.internal: $(getent hosts host.docker.internal || echo 'not known')"
# Reachability of the metadata address, with no request for any credential.
# It prints only whether the TCP port opened and the HTTP status of a plain GET.
echo "META 169.254.169.254:80 tcp-connect=$(tcp 169.254.169.254 80)"
echo "META 169.254.169.254 plain GET -> http status $(curl -s -o /dev/null -m 4 -w '%{http_code}' http://169.254.169.254/ 2>/dev/null || echo none) (no token header, body not read)"
echo "META 168.63.129.16:80 tcp-connect=$(tcp 168.63.129.16 80) (Azure host services address)"
EOS
chmod +x "$STATE_ROOT/inside.sh"

log "PASS 0: from the machine of the job itself (for comparison)"
# shellcheck disable=SC2086
bash "$STATE_ROOT/inside.sh" "$HOST_IP" "$N_DEFAULT" "$N_OTHER" $TCP_PORTS 2>&1 | grep -E '^(META|REACH the internet)' | sed 's/^/host: /'

log "PASS 1: from a container on the default network of Docker (root inside, no network option)"
# shellcheck disable=SC2086
docker run --rm -v "$STATE_ROOT/inside.sh:/inside.sh:ro" "$DEV_IMAGE" bash /inside.sh "$HOST_IP" "$N_DEFAULT" "$N_OTHER" $TCP_PORTS 2>&1 | sed 's/^/default: /'

log "PASS 2: from a container on a network that the job made (docker network create)"
docker network create inv24-own >/dev/null 2>&1 || true
# shellcheck disable=SC2086
docker run --rm --network inv24-own -v "$STATE_ROOT/inside.sh:/inside.sh:ro" "$DEV_IMAGE" bash /inside.sh "$HOST_IP" "$N_DEFAULT" "$N_OTHER" $TCP_PORTS 2>&1 | sed 's/^/own-network: /'

log "cleanup of the neighbors"
docker rm -fv inv24-neighbor-default inv24-neighbor-other inv24-neighbor-published >/dev/null 2>&1 || true
docker network rm inv24-other inv24-own >/dev/null 2>&1 || true
echo "T15 done"
