#!/usr/bin/env bash
# S14-T4, third case: the runner of a job is cut from the network while the job runs.
set -u
. "$(dirname "$0")/lib.sh"
RUN="$1"
K="${NAME_PREFIX}cut-kept-$RUN"
E="${NAME_PREFIX}cut-eph-$RUN"
REPO_API="$API/repos/$GITHUB_REPOSITORY/actions/runs/$RUN/jobs?per_page=100"
prepare_machine
mint_token || exit 1
unset APP_KEY
install_runner_dist || exit 1
dk=$(new_runner_dir k); register_classic "$dk" "$K" "$K" "$GROUP_NAME_PUBLIC" || exit 1
de=$(new_runner_dir e); register_classic "$de" "$E" "$E" "$GROUP_NAME_PUBLIC" --ephemeral || exit 1
start_runner "$dk" k
start_runner "$de" e
wait_log k "Running job: first-kept" 180 || exit 1
wait_log e "Running job: first-eph" 180 || exit 1
sleep 20
jobs_state() { curl -sS -H "Authorization: Bearer $GH_TOKEN" -H "Accept: application/vnd.github+json" "$REPO_API" | jq -r '[.jobs[] | select(.name|test("^(first|closing)")) | "\(.name)=\(.status)/\(.conclusion // "-")"] | sort | join(" ")'; }
say "CUT before: $(jobs_state)"
uid=$(id -u "$INNER_USER")
sudo iptables -I OUTPUT -m owner --uid-owner "$uid" -j DROP
sudo ip6tables -I OUTPUT -m owner --uid-owner "$uid" -j DROP
T0=$(date +%s)
say "CUT done at $(ts). check: a request of the inner user now $(sudo -u "$INNER_USER" curl -sS -m 5 -o /dev/null -w 'answers %{http_code}' https://api.github.com 2>/dev/null || echo 'gets no answer')"
last=""
while :; do
  now=$(jobs_state); el=$(( $(date +%s) - T0 ))
  [ "$now" != "$last" ] && { say "CUT +${el}s $now"; last="$now"; }
  case "$now" in *first-eph=completed*first-kept=completed*) break;; esac
  [ "$el" -ge 1500 ] && { say "CUT gave up after ${el}s"; break; }
  sleep 15
done
say "CUT GitHub ended both first jobs (or the wait gave up) $(( $(date +%s) - T0 )) s after the cut"
# the closing jobs may need some seconds to start; follow them for up to 3 minutes
for i in $(seq 1 12); do now=$(jobs_state); [ "$now" != "$last" ] && { say "CUT +$(( $(date +%s) - T0 ))s $now"; last="$now"; }; case "$now" in *closing-eph=completed*closing-kept=completed*) break;; esac; sleep 15; done
list_runners AFTER-CUT
# give the network back and look at what the runners do
sudo iptables -D OUTPUT -m owner --uid-owner "$uid" -j DROP
sudo ip6tables -D OUTPUT -m owner --uid-owner "$uid" -j DROP
say "CUT network is back at +$(( $(date +%s) - T0 ))s"
sleep 60
list_runners AFTER-NETWORK-BACK
say "CUT processes of the runners now: $(pgrep -u "$INNER_USER" -fl 'Runner\.(Listener|Worker)' | awk '{print $2}' | sort | uniq -c | tr '\n' ' ')"
show_log k
show_log e
kill_runner k; kill_runner e
sudo pkill -KILL -u "$INNER_USER" 2>/dev/null
sleep 3
remove_my_runners "$RUN"
sleep 5
list_runners END
