#!/usr/bin/env bats
# The command job-chain: the jobs of one chain share a folder, every other job
# gets the normal one, and a chain is removed with everything in it.

load helpers

# setup_file builds the command once.
setup_file() {
  (cd "$(repository_root)" && go build -o "$BATS_FILE_TMPDIR/job-chain" ./cmd/job-chain)
}

# setup lays out the working folder of the repository "app", as the runner
# application does it, with one file in it.
setup() {
  work="$BATS_TEST_TMPDIR/work"
  export GITHUB_WORKSPACE="$work/app/app"
  mkdir -p "$GITHUB_WORKSPACE"
  echo normal > "$GITHUB_WORKSPACE/file"
}

# job_chain runs the command.
job_chain() {
  "$BATS_FILE_TMPDIR/job-chain" "$@"
}

# next_job [chain] does what happens at the start of a job.
next_job() {
  job_chain put-back
  [ $# -eq 0 ] || job_chain use "$1"
}

@test "the jobs of a chain share a folder, and a job without a chain gets the normal one" {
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

@test "what a job lays next to the working folder belongs to its chain" {
  next_job issue-1
  mkdir "$GITHUB_WORKSPACE/../kept"
  next_job
  [ ! -e "$GITHUB_WORKSPACE/../kept" ]
  next_job issue-1
  [ -d "$GITHUB_WORKSPACE/../kept" ]
}

@test "the chains of two repositories with the same name are two chains" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  GITHUB_WORKSPACE="$work/other/other"
  mkdir -p "$GITHUB_WORKSPACE"
  next_job issue-1
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
}

@test "a chain is removed with everything in it, also with files of other users" {
  next_job issue-1
  sudo mkdir -p "$GITHUB_WORKSPACE/../kept/inside"
  sudo chmod -R 700 "$GITHUB_WORKSPACE/../kept"
  next_job issue-2
  next_job
  job_chain remove issue-1
  [ "$(ls -A "$work/_chains/app")" = issue-2 ]
  # A chain that does not exist is removed already.
  job_chain remove issue-1
  next_job issue-1
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
  [ ! -e "$GITHUB_WORKSPACE/../kept" ]
}

@test "a job uses one chain only, and does not remove the one that it uses" {
  next_job issue-1
  run job_chain use issue-2
  [ "$status" -eq 1 ]
  [[ "$output" == *'already uses the chain "issue-1"'* ]]
  run job_chain remove issue-1
  [ "$status" -eq 1 ]
  [[ "$output" == *'uses the chain "issue-1"'* ]]
  # Naming the same chain again changes nothing.
  echo one > "$GITHUB_WORKSPACE/file"
  job_chain use issue-1
  [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
}

@test "no name of a chain leads out of the folder of the chains" {
  echo outside > "$work/outside"
  for name in .. . ../.. ../../app /etc "a/../../.." ".unfinished-1" "with space" $'two\nlines'; do
    next_job "$name"
    echo "$name" > "$GITHUB_WORKSPACE/file"
    next_job
    [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  done
  [ "$(ls -A "$work" | sort | tr '\n' ' ')" = "_chains app outside " ]
  [ "$(ls -A "$work/_chains")" = app ]
  for name in .. . ../.. ../../app /etc; do
    next_job "$name"
    [ "$(cat "$GITHUB_WORKSPACE/file")" = "$name" ]
    next_job
    job_chain remove "$name"
  done
  [ "$(cat "$work/outside")" = outside ]
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
}

@test "a name that is empty or too long is refused" {
  run job_chain use ""
  [ "$status" -eq 1 ]
  [[ "$output" == *"is empty"* ]]
  run job_chain use "$(printf 'a%.0s' {1..300})"
  [ "$status" -eq 1 ]
  [[ "$output" == *"is too long"* ]]
}

@test "folders that are mixed up stop the job, and nothing is moved" {
  next_job issue-1
  rm "$GITHUB_WORKSPACE/../.chain"
  echo one > "$GITHUB_WORKSPACE/file"
  run next_job issue-1
  [ "$status" -eq 1 ]
  [[ "$output" == *"mixed up"* ]]
  [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
}

@test "a working folder in another form than the one of the runner application stops only the jobs that name a chain" {
  GITHUB_WORKSPACE="$work/app" run job_chain use issue-1
  [ "$status" -eq 1 ]
  [[ "$output" == *"as the runner application lays it out"* ]]
  # A job that names no chain goes on.
  GITHUB_WORKSPACE="$work/app" run job_chain put-back
  [ "$status" -eq 0 ]
}

@test "a chain that root makes, as in a job container, belongs to the user of the runner" {
  sudo --preserve-env=GITHUB_WORKSPACE "$BATS_FILE_TMPDIR/job-chain" use issue-1
  [ "$(stat -c %u "$work/_chains" "$work/_chains/app" "$work/app" "$GITHUB_WORKSPACE" | sort -u)" = "$(stat -c %u "$work")" ]
  next_job
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
}
