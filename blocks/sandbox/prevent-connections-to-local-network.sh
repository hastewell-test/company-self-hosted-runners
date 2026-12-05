#!/bin/sh
set -eu

user_id=${1:?}
local_network_address_ranges_file=$(dirname "$0")/local-network-address-ranges.txt
local_ipv4_ranges=$(grep -v : "$local_network_address_ranges_file")
local_ipv6_ranges=$(grep : "$local_network_address_ranges_file")

add_rules() {
  iptables_command=$1
  address_ranges=$2
  "$iptables_command" --new-chain reject-local-network || return 1
  "$iptables_command" --append reject-local-network --out-interface lo --jump RETURN || return 1
  "$iptables_command" --append reject-local-network \
    --match conntrack --ctstate ESTABLISHED,RELATED --jump RETURN || return 1
  for address_range in $address_ranges; do
    "$iptables_command" --append reject-local-network --destination "$address_range" --jump REJECT || return 1
  done
  "$iptables_command" --insert OUTPUT 1 --match owner --uid-owner "$user_id" --jump reject-local-network
}

add_rules iptables "$local_ipv4_ranges"
if ! add_rules ip6tables "$local_ipv6_ranges" 2> /dev/null; then
  sysctl -qw net.ipv6.conf.all.disable_ipv6=1 net.ipv6.conf.default.disable_ipv6=1
fi
