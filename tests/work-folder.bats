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
  work_folder put-back
  [ $# -eq 0 ] || work_folder use "$1"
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

@test "folders that are mixed up stop every job, and nothing is moved or removed" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  rm "$work/@named/app/issue-1/.normal-folder"
  for command in put-back "use issue-1" "remove issue-1"; do
    run work_folder $command
    [ "$status" -eq 1 ]
    [[ "$output" == *"mixed up"* ]]
  done
  [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
  [ "$(cat "$work/@named/app/issue-1/app/file")" = normal ]
}

@test "the start of the next job finishes what a stopped job left unfinished" {
  next_job issue-1
  next_job
  # A removal that was stopped, and folders that root made in a job container.
  sudo mkdir -p "$work/@named/app/.unfinished-1/issue-2/inside"
  sudo chown 0:0 "$work/@named" "$work/@named/app"
  sudo --preserve-env=GITHUB_WORKSPACE "$BATS_FILE_TMPDIR/work-folder" put-back
  [ "$(ls -A "$work/@named/app")" = issue-1 ]
  next_job issue-3
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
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
