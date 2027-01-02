#!/usr/bin/env bats
# The command work-folder: jobs that ask for the same name share a
# folder, every other job gets the normal one, and a folder is removed with
# everything in it.

load helpers

# setup_file builds the command once.
setup_file() {
  (cd "$(repository_root)" && go build -o "$BATS_FILE_TMPDIR/work-folder" ./cmd/work-folder)
}

# setup lays out the working folder of the repository "app", as the runner
# application does it, with one file in it.
setup() {
  work="$BATS_TEST_TMPDIR/work"
  export GITHUB_WORKSPACE="$work/app/app"
  mkdir -p "$GITHUB_WORKSPACE"
  echo normal > "$GITHUB_WORKSPACE/file"
}

# work_folder runs the command.
work_folder() {
  "$BATS_FILE_TMPDIR/work-folder" "$@"
}

# next_job [name] does what happens at the start of a job.
next_job() {
  work_folder put-back || return
  [ $# -eq 0 ] || work_folder use "$1"
}

# next_job_as_root is the start of a job on a runner, where it runs as root.
next_job_as_root() {
  sudo --preserve-env=GITHUB_WORKSPACE "$BATS_FILE_TMPDIR/work-folder" put-back
}

@test "jobs that ask for the same name share a folder, and a job that asks for none gets the normal one" {
  next_job issue-1
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
  echo one > "$GITHUB_WORKSPACE/file"
  next_job
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  next_job issue-2
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
  next_job issue-1
  [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
}

@test "what a job lays next to the working folder belongs to its folder" {
  next_job issue-1
  mkdir "$GITHUB_WORKSPACE/../kept"
  next_job
  [ ! -e "$GITHUB_WORKSPACE/../kept" ]
  next_job issue-1
  [ -d "$GITHUB_WORKSPACE/../kept" ]
}

@test "the same name in two repositories means two folders" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  GITHUB_WORKSPACE="$work/other/other"
  mkdir -p "$GITHUB_WORKSPACE"
  next_job issue-1
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
}

@test "a folder is removed with everything in it, also with files of other users" {
  next_job issue-1
  sudo mkdir -p "$GITHUB_WORKSPACE/../kept/inside"
  sudo chmod -R 700 "$GITHUB_WORKSPACE/../kept"
  next_job issue-2
  next_job
  work_folder remove issue-1
  [ "$(ls -A "$work/@named/app")" = issue-2 ]
  # A folder that does not exist is removed already.
  work_folder remove issue-1
  next_job issue-1
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
  [ ! -e "$GITHUB_WORKSPACE/../kept" ]
}

@test "a job uses one named folder only, and does not remove the one that it uses" {
  next_job issue-1
  run work_folder use issue-2
  [ "$status" -eq 1 ]
  [[ "$output" == *'already works in the folder "issue-1"'* ]]
  run work_folder remove issue-1
  [ "$status" -eq 1 ]
  [[ "$output" == *'works in the folder "issue-1"'* ]]
  # Asking for the same folder again changes nothing.
  echo one > "$GITHUB_WORKSPACE/file"
  work_folder use issue-1
  [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
}

@test "no name leads out of the place of the named folders" {
  echo outside > "$work/outside"
  for name in .. . ../.. ../../app /etc "a/../../.." ".unfinished-1" "with space" $'two\nlines'; do
    next_job "$name"
    echo "$name" > "$GITHUB_WORKSPACE/file"
    next_job
    [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  done
  [ "$(ls -A "$work" | sort | tr '\n' ' ')" = "@named app outside " ]
  [ "$(ls -A "$work/@named")" = app ]
  for name in .. . ../.. ../../app /etc; do
    next_job "$name"
    [ "$(cat "$GITHUB_WORKSPACE/file")" = "$name" ]
    next_job
    work_folder remove "$name"
  done
  [ "$(cat "$work/outside")" = outside ]
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
}

@test "a name that is empty or too long is refused" {
  run work_folder use ""
  [ "$status" -eq 1 ]
  [[ "$output" == *"is empty"* ]]
  run work_folder use "$(printf 'a%.0s' {1..300})"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is too long"* ]]
}

@test "a job that empties its named folder, with the hidden files, still leaves the normal folder to the next job" {
  for marker in removed emptied; do
    next_job issue-1
    if [ "$marker" = removed ]; then
      find "$GITHUB_WORKSPACE/.." -mindepth 1 -delete
      mkdir "$GITHUB_WORKSPACE"
    else
      : > "$GITHUB_WORKSPACE/../.work-folder"
    fi
    echo one > "$GITHUB_WORKSPACE/file"
    next_job
    [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
    next_job issue-1
    [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
    next_job
    work_folder remove issue-1
    [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  done
}

# set_aside <what the last run printed> prints the files in the folders that
# the start of the job set aside.
set_aside() {
  local place=${1##* lies in }
  [ -d "$place" ]
  find "$place" -name file -exec cat {} + | sort | tr '\n' ' '
}

@test "folders whose signs are gone are given to no job, and nothing in them is lost" {
  waits="$work/@named/app/issue-1"
  used="$work/app"
  for gone in "$waits/.normal-folder" "$waits/.normal-folder $used/.work-folder" "$used/.work-folder"; do
    next_job issue-1
    echo one > "$GITHUB_WORKSPACE/file"
    rm $gone
    [ "$gone" != "$used/.work-folder" ] || cp "$work/@named/app/issue-1/.normal-folder" "$used/"
    run next_job
    [ "$status" -eq 0 ]
    if [ "$gone" = "$used/.work-folder" ]; then
      # The normal folder keeps its sign, so there is no doubt.
      [ -z "$output" ]
      [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
      run next_job
      [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
    else
      [[ "$output" == *"mixed up"* ]]
      [ "$(set_aside "$output")" = "normal one " ]
      [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
      # The next jobs work as always.
      echo normal > "$GITHUB_WORKSPACE/file"
      next_job issue-1
      [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
      next_job
      [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
    fi
  done
}

@test "a file where only folders belong does not stop the next job, which gets none of the named folders" {
  for place in app/note app .; do
    next_job issue-1
    echo one > "$GITHUB_WORKSPACE/of-issue-1"
    rm -rf "$work/@named/$place" 2> /dev/null || rm -rf "$work/@named"
    echo note > "$(realpath -m "$work/@named/$place")"
    next_job
    [ ! -e "$GITHUB_WORKSPACE/of-issue-1" ]
    grep -rqx note "$work/@set-aside"
    rm -r "$work/@set-aside"
  done
}

@test "a start that is stopped while it sets folders aside leaves the folder of a name to no job" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  rm "$work/app/.work-folder" "$work/@named/app/issue-1/.normal-folder"
  # An ordinary user cannot move this folder, so the start ends in the middle.
  chmod 755 "$work/@named/app/issue-1"
  sudo chown 0:0 "$work/@named/app/issue-1"
  run next_job
  [ ! -e "$GITHUB_WORKSPACE/file" ]
  # The runner application makes the working folder before every job.
  mkdir -p "$GITHUB_WORKSPACE"
  next_job_as_root
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
  # The folder of the test can be removed again.
  sudo chown -R "$(id -u):$(id -g)" "$work"
}

@test "a job that mixes up the folders cannot use or remove one any more" {
  next_job issue-1
  next_job
  rm "$work/@named/app/issue-1/.work-folder"
  for command in "use issue-1" "use issue-2" "remove issue-1"; do
    run work_folder $command
    [ "$status" -eq 1 ]
    [[ "$output" == *"mixed up"* ]]
  done
  [ -d "$work/@named/app/issue-1/app" ]
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
}

@test "the start of the next job finishes what a stopped job left unfinished" {
  next_job issue-1
  next_job
  # A removal that was stopped, and what root made in a job container.
  sudo mkdir -p "$work/@named/app/.unfinished-1/issue-2/inside"
  sudo touch "$work/app/.normal-folder"
  sudo chown 0:0 "$work/@named" "$work/@named/app" "$work/app" "$GITHUB_WORKSPACE" "$work/app/.normal-folder"
  next_job_as_root
  [ "$(ls -A "$work/@named/app")" = issue-1 ]
  [ ! -e "$work/app/.normal-folder" ]
  owner=$(stat -c %u "$work")
  [ "$(stat -c %u "$work/@named" "$work/@named/app" "$work/app" "$GITHUB_WORKSPACE" | sort -u)" = "$owner" ]
  next_job issue-3
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
  next_job
  # The next job can be one of another repository, which has no named folder.
  sudo chown 0:0 "$work/@named"
  GITHUB_WORKSPACE="$work/other/other"
  mkdir -p "$GITHUB_WORKSPACE"
  next_job_as_root
  [ "$(stat -c %u "$work/@named")" = "$owner" ]
}

@test "a working folder in another form than the one of the runner application stops only the jobs that ask for a folder" {
  GITHUB_WORKSPACE="$work/app" run work_folder use issue-1
  [ "$status" -eq 1 ]
  [[ "$output" == *"as the runner application lays it out"* ]]
  # A job that asks for none goes on.
  GITHUB_WORKSPACE="$work/app" run work_folder put-back
  [ "$status" -eq 0 ]
}

@test "a folder that root makes, as in a job container, belongs to the user of the runner" {
  sudo --preserve-env=GITHUB_WORKSPACE "$BATS_FILE_TMPDIR/work-folder" use issue-1
  [ "$(stat -c %u "$work/@named" "$work/@named/app" "$work/app" "$GITHUB_WORKSPACE" | sort -u)" = "$(stat -c %u "$work")" ]
  next_job
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
}
