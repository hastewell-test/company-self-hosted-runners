#!/usr/bin/env bash
# Run inside a job on the kept runner. Root inside a container writes into the working folder.
set -u
echo "RESULT T24 $GITHUB_JOB user of the job: $(id -un) uid=$(id -u), working folder: $GITHUB_WORKSPACE owner=$(stat -c '%U:%G %a' "$GITHUB_WORKSPACE")"
docker run --rm -v "$GITHUB_WORKSPACE:/w" alpine:3.23 sh -c '
  cd /w
  echo "from root" > root-flat.txt; chmod 644 root-flat.txt
  echo "secret" > root-600.txt; chmod 600 root-600.txt
  mkdir -p root-dir/sub && echo x > root-dir/sub/file.txt && chmod -R go-w root-dir
  echo other > other-uid.txt && chown 7777:7777 other-uid.txt
  [ -f README.md ] && echo "changed by root" >> README.md
  [ -d .git ] && echo "RESULT T24 inside: .git exists, owner $(stat -c %u:%g .git)"
  echo "RESULT T24 inside: wrote as uid=$(id -u)"; ls -lan /w | sed "s/^/  inside: /"
'
try() { local what="$1"; shift; if out=$("$@" 2>&1); then echo "RESULT T24 later step: $what -> worked"; else echo "RESULT T24 later step: $what -> refused ($(echo "$out" | tail -1 | cut -c1-120))"; fi; }
try "read root-600.txt" cat root-600.txt
try "append to root-flat.txt" bash -c 'echo more >> root-flat.txt'
try "overwrite root-flat.txt by a new file" bash -c 'echo new > tmp.$$ && mv -f tmp.$$ root-flat.txt'
try "create a file in root-dir" touch root-dir/new.txt
try "delete root-600.txt" rm -f root-600.txt
try "delete root-dir" rm -rf root-dir
try "delete other-uid.txt" rm -f other-uid.txt
[ -d .git ] && try "git status" git status --short
ls -lan | sed 's/^/  after: /'
# write the root files again, so that the next job finds all of them
docker run --rm -v "$GITHUB_WORKSPACE:/w" alpine:3.23 sh -c 'cd /w; echo secret > root-600.txt; chmod 600 root-600.txt; echo flat > root-flat2.txt; mkdir -p root-dir/sub; echo x > root-dir/sub/file.txt; chmod -R go-w root-dir; echo other > other-uid.txt; chown 7777:7777 other-uid.txt'
echo "RESULT T24 $GITHUB_JOB left for the next job:"; ls -lan | sed 's/^/  left: /'
