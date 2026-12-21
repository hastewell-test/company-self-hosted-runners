#!/usr/bin/env bash
# S16-T24, second half: root inside a container writes into the working folder of a kept runner. A later job with the checkout step follows.
set -u
. "$(dirname "$0")/lib.sh"
RUN="$1"
A="${NAME_PREFIX}t24-a-$RUN"   # sequence A: a checkout before, so the folder is a repository
B="${NAME_PREFIX}t24-b-$RUN"   # sequence B: no checkout before
prepare_machine
say "MACHINE the inner user has sudo: $(sudo -u "$INNER_USER" sudo -n true 2>/dev/null && echo yes || echo no)"
mint_token || exit 1
unset APP_KEY
install_runner_dist || exit 1
da=$(new_runner_dir a); register_classic "$da" "$A" "$A" "$GROUP_NAME_PUBLIC" || exit 1
db=$(new_runner_dir b); register_classic "$db" "$B" "$B" "$GROUP_NAME_PUBLIC" || exit 1
start_runner "$da" a
start_runner "$db" b
wait_log a "Job a3-checkout-again completed" 420
wait_log b "Job b2-checkout completed" 420
sleep 3
for d in "$da" "$db"; do
  say "RESULT T24 working folder of $d at the end:"
  sudo find "$d/_work/company-self-hosted-runners/company-self-hosted-runners" -maxdepth 2 -not -path '*/.git/*' -printf '  %M %u:%g %P\n' | head -40
done
stop_runner a; stop_runner b
show_log a; show_log b
remove_my_runners "$RUN"
list_runners END
