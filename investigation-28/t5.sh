#!/usr/bin/env bash
# S13-T5: the script before the job swaps the working folder. Three forms: move the content, a link or a mount, the path command.
set -u
. "$(dirname "$0")/lib.sh"
RUN="$1"
K="${NAME_PREFIX}t5-kept-$RUN"
prepare_machine
mint_token || exit 1
unset APP_KEY
install_runner_dist || exit 1
# the mount form needs root rights: the inner user may run mount and umount, and nothing else, as root
echo "$INNER_USER ALL=(root) NOPASSWD: /usr/bin/mount, /usr/bin/umount" | sudo tee /etc/sudoers.d/inner-mount >/dev/null
hook=$(put_hook t5-job-started.sh <<'HOOK'
#!/bin/bash
WS="$GITHUB_WORKSPACE"
RW="${RUNNER_WORKSPACE:-$(dirname "$WS")}"
ST="$HOME/stash"
mkdir -p "$ST"
echo "HOOK job=$GITHUB_JOB GITHUB_WORKSPACE=$WS RUNNER_WORKSPACE=${RUNNER_WORKSPACE:-unset} exists=$([ -d "$WS" ] && echo yes || echo no) user=$(id -un) cwd=$PWD"
move_out() { mkdir -p "$ST/$1"; find "$WS" -mindepth 1 -maxdepth 1 -exec mv -t "$ST/$1" {} + ; }
move_in()  { find "$ST/$1" -mindepth 1 -maxdepth 1 -exec mv -t "$WS" {} + ; }
case "$GITHUB_JOB" in
  a2-moved)     move_out a1 && echo "HOOK moved the content of a1 away";;
  a3-restored)  move_out a2 && move_in a1 && echo "HOOK moved a2 away and a1 back";;
  b1-link)      mv "$WS" "$RW/kept-main" && mkdir -p "$RW/swap-b" && ln -s swap-b "$WS" && echo "HOOK the working folder is now a link: $(ls -ld "$WS")";;
  b2-link-container) echo "HOOK link left in place: $(ls -ld "$WS")";;
  b3-mount)     rm "$WS" && mv "$RW/kept-main" "$WS" && mkdir -p "$RW/swap-m" && sudo /usr/bin/mount --bind "$RW/swap-m" "$WS" && echo "HOOK mounted: $(findmnt -n -o SOURCE,TARGET "$WS")";;
  b4-mount-container) echo "HOOK mount left in place: $(findmnt -n -o SOURCE,TARGET "$WS")";;
  b5-unmounted) cd / && sudo /usr/bin/umount "$WS" && echo "HOOK unmounted";;
  c1-path)      mkdir -p "$RW/alt-c" && echo "::internal-set-repo-path repoFullName=$GITHUB_REPOSITORY,workspaceRepo=true::$RW/alt-c" && echo "HOOK sent the path command in the form with two colons for $RW/alt-c";;
  c2-path-container)
                mkdir -p "$RW/alt-c" && echo "##[internal-set-repo-path repoFullName=$GITHUB_REPOSITORY;workspaceRepo=true]$RW/alt-c" && echo "HOOK sent the path command in the form with brackets for $RW/alt-c";;
  *)            echo "HOOK nothing to do";;
esac
rc=$?
echo "HOOK end rc=$rc"
exit 0
HOOK
)
dk=$(new_runner_dir k); set_runner_env "$dk" "ACTIONS_RUNNER_HOOK_JOB_STARTED=$hook"
register_classic "$dk" "$K" "$K" "$GROUP_NAME_PUBLIC" || exit 1
start_runner "$dk" k
wait_log k "Job c3-after completed" 600
sleep 3
say "RESULT T5 folders of the runner at the end:"
sudo find "$dk/_work" -maxdepth 3 -not -path '*/_actions/*' -not -path '*/_temp/*' -not -path '*/_tool/*' -printf '  %M %u:%g %p -> %l\n' | sed 's/ -> $//'
say "RESULT T5 tracking file:"
sudo find "$dk/_work/_PipelineMapping" -name '*.json' -exec cat {} \; | sed 's/^/  /'
stop_runner k
show_log k
remove_my_runners "$RUN"
list_runners END
