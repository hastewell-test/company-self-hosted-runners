#!/usr/bin/env bash
# investigation test 24, part T24 (the half that needs no kept runner):
# root inside a container writes files into the working folder of the job.
# Then later steps of the SAME job, which run as the user of the runner (not
# as root of a container), try to read, change and delete those files.
# This shows who owns the files that root inside writes, and whether the
# ordinary later steps can change and delete them.
#
# The half that needs a kept runner (a second job with the checkout step on the
# same runner) is not run here. A runner of GitHub is a fresh machine for each
# job, so that half needs a persisted runner, which this piece does not have.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
show_versions
docker pull -q "$DEV_IMAGE" >/dev/null; echo "dev container image: $(show_image "$DEV_IMAGE")"

WD="$WORK_ROOT/t24"
rm -rf "$WD"; mkdir -p "$WD"
echo "the user of the runner (the user of the later steps): $(id -un) uid=$(id -u) gid=$(id -g)"
echo "a file that the runner user wrote before the container" > "$WD/from-the-runner.txt"
echo "working folder: $WD"
echo "owners before the container:"
ls -ln "$WD" | tail -n +2 | awk '{print "  "$3":"$4" "$1" "$NF}'

log "root inside the dev container writes into the working folder (bind mount, no user mapping option)"
docker run --rm -v "$WD:/work" -w /work "$DEV_IMAGE" bash -c '
  echo "inside: user $(id -u):$(id -g)"
  echo "written by root(0) inside" > root-wrote.txt
  mkdir -p subdir && echo "in a subdir, by root inside" > subdir/deep.txt
  # a file as another user number inside, like an inner container would make
  useradd -u 7777 claudetest 2>/dev/null || true
  install -o 7777 -g 7777 -m 644 /dev/null as-uid-7777.txt && echo "written as uid 7777 inside" > as-uid-7777.txt
  chmod 600 root-wrote.txt
  echo "inside, after writing:"; ls -ln | tail -n +2 | awk "{print \"  \"\$3\":\"\$4\" \"\$1\" \"\$NF}"
'

log "the owners of the files on the machine of the job, after the container"
ls -ln "$WD" | tail -n +2 | awk '{print "  "$3":"$4" "$1" "$NF}'
echo "RESULT T24 owner-of-root-file: $(stat -c '%u:%g (%U:%G) mode %a' "$WD/root-wrote.txt")"
echo "RESULT T24 owner-of-uid7777-file: $(stat -c '%u:%g (%U:%G) mode %a' "$WD/as-uid-7777.txt")"

log "a later step, as the user of the runner and WITHOUT sudo, tries to read / change / delete"
try "read-root-file"    cat "$WD/root-wrote.txt"
try "append-root-file"  bash -c "echo 'a later step appended this' >> '$WD/root-wrote.txt'"
try "overwrite-root-file" bash -c "echo 'a later step overwrote this' > '$WD/root-wrote.txt'"
try "delete-root-file"   rm -f "$WD/root-wrote.txt"
try "delete-subdir"      rm -rf "$WD/subdir"
echo "after the attempts without sudo, the folder holds:"
ls -ln "$WD" | tail -n +2 | awk '{print "  "$3":"$4" "$1" "$NF}'

log "a later step WITH sudo tries the same (a runner of GitHub gives passwordless sudo)"
try "sudo-overwrite-root-file" sudo bash -c "echo 'a later step with sudo overwrote this' > '$WD/root-wrote.txt' 2>/dev/null || echo '(file was already gone)'"
try "sudo-delete-everything"   sudo rm -rf "$WD"
echo "RESULT T24 folder-after-sudo-delete: $( [ -d "$WD" ] && echo 'still there' || echo 'gone' )"

log "the same, emulating the checkout action's clean (git clean -ffdx), without sudo"
# This stands in for 'a second checkout step finds the files'. A fresh runner has
# no kept files, so this is only the clean behaviour on files of a foreign owner.
CD="$WORK_ROOT/t24-git"; rm -rf "$CD"; mkdir -p "$CD"; ( cd "$CD" && git init -q && git config user.email a@b.c && git config user.name t && echo base > base.txt && git add -A && git commit -qm base )
docker run --rm -v "$CD:/work" -w /work "$DEV_IMAGE" bash -c 'echo "left by root inside, not tracked" > untracked-by-root.txt; chmod 600 untracked-by-root.txt'
echo "the git working tree holds a file left by root inside:"; ls -ln "$CD" | tail -n +2 | awk '{print "  "$3":"$4" "$1" "$NF}'
try "git-clean-without-sudo" bash -c "cd '$CD' && git clean -ffdx"
echo "RESULT T24 git-clean-removed-root-file: $( [ -e "$CD/untracked-by-root.txt" ] && echo 'no, the file is still there' || echo 'yes, the file was removed' )"
sudo rm -rf "$CD" 2>/dev/null || true
echo "T24 done"
