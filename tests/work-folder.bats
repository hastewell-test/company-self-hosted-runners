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
# application does it, with one file in it that a job left.
setup() {
  work="$BATS_TEST_TMPDIR/work"
  mkdir "$work"
  export GITHUB_WORKSPACE="$work/app/app"
  next_job
  echo normal > "$GITHUB_WORKSPACE/file"
}

# work_folder runs the command.
work_folder() {
  "$BATS_FILE_TMPDIR/work-folder" "$@"
}

# next_job [name] does what happens before and at the start of a job.
next_job() {
  work_folder put-back "$work" || return
  # The runner application makes the working folder when it is missing.
  mkdir -p "$GITHUB_WORKSPACE"
  work_folder put-back || return
  [ $# -eq 0 ] || work_folder use "$1"
}

# next_job_as_root is the start of a job on a runner, where it runs as root.
next_job_as_root() {
  sudo "$BATS_FILE_TMPDIR/work-folder" put-back "$work"
  sudo mkdir -p "$GITHUB_WORKSPACE"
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
  next_job issue-1
  find "$GITHUB_WORKSPACE/.." -mindepth 1 -delete
  mkdir "$GITHUB_WORKSPACE"
  echo one > "$GITHUB_WORKSPACE/file"
  next_job
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  next_job issue-1
  [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
  next_job
  work_folder remove issue-1
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
}

# set_aside prints the files that were set aside.
set_aside() {
  find "$work/@set-aside" -type f -exec cat {} + | sort | tr '\n' ' '
}

@test "a folder without a valid label is given to no job, and nothing in it is lost" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  next_job
  # A folder that was removed and made again, and a copy with everything that
  # belongs to a folder.
  for content in new one; do
    rm -rf "$work/app"
    if [ "$content" = new ]; then
      mkdir -p "$GITHUB_WORKSPACE"
      echo new > "$GITHUB_WORKSPACE/file"
    else
      cp -a "$work/@named/app/issue-1" "$work/app"
    fi
    run next_job
    [ "$status" -eq 0 ]
    [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
    # The log of this job says where the folder lies, and no later one does.
    place=${output##* it lies in }
    [ "$(cat "$place/app/app/file")" = "$content" ]
    run next_job
    [ -z "$output" ]
  done
  [ "$(set_aside)" = "new one " ]
  next_job issue-1
  [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
}

@test "what lies where only folders belong is set aside, and the next job gets the normal folder" {
  next_job issue-1
  for before in "" issue-1; do
    for stray in "@named/app/note" "@named/app/50%" "@named/app/.in-use" "@named/note" "@set-aside"; do
      next_job $before
      echo note > "$work/$stray"
      run next_job
      [ "$status" -eq 0 ]
      [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
      grep -rqx note "$work/@set-aside"
      if [ "$stray" != "@set-aside" ]; then
        [ "$(cat "${output##* it lies in }/${stray##*/}")" = note ]
      fi
      rm -r "$work/@set-aside"
      # Nothing is left of it.
      [ "$(ls -A "$work" | tr '\n' ' ')" = "@named app " ]
    done
  done
}

@test "a cleanup job removes what was set aside long enough ago, and nothing else" {
  next_job issue-1
  for age in 8 6; do
    echo "$age" > "$work/@named/app/note"
    run next_job
    touch -d "$age days ago" "${output##* it lies in }"
  done
  # A thing of another repository stays.
  GITHUB_WORKSPACE="$work/other/other" next_job issue-1
  echo other > "$work/@named/other/note"
  GITHUB_WORKSPACE="$work/other/other" next_job
  # What a job moves to this place itself is found as well, and its time begins
  # when the runner finds it.
  mkdir "$work/@set-aside/old"
  echo old > "$work/@set-aside/old/file"
  touch -d "100 days ago" "$work/@set-aside/old"
  next_job
  [ "$(set_aside)" = "6 8 old other " ]
  run work_folder remove-set-aside 7
  [ "$status" -eq 0 ]
  [ "$(grep -c "^removed " <<<"$output")" = 1 ]
  [ "$(set_aside)" = "6 old other " ]
  work_folder remove-set-aside 0
  [ "$(set_aside)" = "other " ]
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  [ -d "$work/@named/app/issue-1" ]
  for days in "" -1 1.5 week; do
    run work_folder remove-set-aside "$days"
    [ "$status" -eq 1 ]
    [[ "$output" == *"not a whole number"* ]]
  done
}

@test "every folder is found wherever it waits, and a named folder is never taken for the normal one" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  for place in "50%" ".unfinished-1"; do
    mv "$work/@named/app/issue-1" "$work/@named/app/$place"
    next_job
    [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
    mv "$work/@named/app/issue-1" "$work/@named/app/$place"
    next_job issue-1
    [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
  done
  # A file in the place where a folder waits does not keep the folder away.
  next_job
  for place in "50%" "stray"; do
    mv "$work/@named/app/issue-1" "$work/@named/app/$place"
    echo note > "$work/@named/app/issue-1"
    next_job issue-1
    [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
    next_job
  done
  work_folder remove-set-aside 0
  # A second normal folder is not lost, whatever its name is.
  next_job
  mv "$work/app" "$BATS_TEST_TMPDIR/first"
  next_job
  mkdir -p "$work/@named/app"
  mv "$BATS_TEST_TMPDIR/first" "$work/@named/app/.unfinished-1"
  next_job issue-1
  [ "$(set_aside)" = "normal " ]
  # Without the normal folder, the next job starts with an empty one.
  rm -r "$work/@named"
  next_job
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
  next_job issue-1
  [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
}

@test "a copy over a folder that exists brings no job into the folder of a name" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/of-issue-1"
  # The copy carries the label of the normal folder onto the named one.
  cp -a "$work/@named/app/issue-1/." "$work/app"
  next_job
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  [ ! -e "$GITHUB_WORKSPACE/of-issue-1" ]
}

@test "something else in the place of the working folder itself leads no job into another folder" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/of-issue-1"
  for name in "" issue-2; do
    next_job $name
    rm -r "$GITHUB_WORKSPACE"
    ln -s "$work/@named/app/issue-1/app" "$GITHUB_WORKSPACE"
    next_job
    run next_job $name
    [ "$status" -eq 0 ]
    [ ! -e "$GITHUB_WORKSPACE/of-issue-1" ]
  done
  next_job issue-1
  [ "$(cat "$GITHUB_WORKSPACE/of-issue-1")" = one ]
}

@test "a folder that a job moves to another repository is no folder of that one, and its own repository hears of it" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  next_job
  GITHUB_WORKSPACE="$work/other/other" next_job issue-2
  mv "$work/@named/app/issue-1" "$work/@named/other/issue-1"
  GITHUB_WORKSPACE="$work/other/other" run next_job issue-1
  [ -z "$output" ]
  [ "$(ls -A "$work/other")" = other ]
  run next_job
  [ "$(cat "${output##* it lies in }/issue-1/app/file")" = one ]
}

@test "a folder of a name that a job moves to the place of another repository is gone before the runner asks for a job" {
  for repository in other _other; do
    next_job issue-1
    echo one > "$GITHUB_WORKSPACE/file"
    next_job
    mv "$work/@named/app/issue-1" "$work/$repository"
    work_folder put-back "$work"
    [ ! -e "$work/$repository" ]
    run next_job
    [ "$(cat "${output##* it lies in }/$repository/app/file")" = one ]
  done
}

@test "a link or a file in the place of a repository leads no job into another folder, and stops none" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  next_job
  mv "$work/app" "$work/@named/app/stray"
  ln -s "$work/@named/app/issue-1" "$work/app"
  work_folder put-back "$work"
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  # The same for a repository that is new on this runner. Its folder has no label.
  mkdir "$work/other"
  ln -s "$work/@named/app/issue-1/app" "$work/other/other"
  work_folder put-back "$work"
  [ ! -e "$work/other/other" ]
  # A file, after the last named folder was removed.
  work_folder remove issue-1
  rm -r "$work/app"
  echo note > "$work/app"
  next_job
}

@test "what a stopped start left in the place of the things set aside is told to a job, and a cleanup removes it" {
  mkdir -p "$work/@set-aside-1" "$work/@set-aside-2" "$work/@set-aside/app-3" "$work/@set-aside/app-4"
  echo note > "$work/@set-aside-1/note"
  echo note > "$work/@set-aside/app-3/note"
  run next_job
  [ "$(grep -c " it lies in " <<< "$output")" -eq 2 ]
  [ "$(ls -A "$work")" = "$(printf '%s\n' @set-aside app)" ]
  [ "$(cat "$work/@set-aside"/*/*/note)" = "$(printf '%s\n' note note)" ]
  run work_folder remove-set-aside 0
  [ -z "$(ls -A "$work/@set-aside")" ]
}

@test "a folder among the named ones that belongs to no repository is set aside, whatever its name is" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  for stray in @set-aside @named _temp issue-9; do
    # The runner application keeps its own folders next to the ones of the jobs.
    mkdir -p "$work/_temp/_temp" "$work/@set-aside" "$work/@named/$stray"
    echo note > "$work/@named/$stray/note"
    run next_job
    [ "$status" -eq 0 ]
    [ "$(cat "${output##* it lies in }/$stray/note")" = note ]
    [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
    [ -d "$work/_temp/_temp" ]
    next_job issue-1
    [ "$(cat "$GITHUB_WORKSPACE/file")" = one ]
  done
  # A job can also move the whole place of the things that were set aside.
  mv "$work/@set-aside" "$work/@named/@set-aside"
  echo note > "$work/@named/app/note"
  for start in 1 2 3; do
    next_job
    [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  done
  work_folder remove-set-aside 0
  [ -z "$(ls -A "$work/@set-aside")" ]
}

@test "a job of one repository that destroys the place of the named folders brings no job of another one into them" {
  next_job issue-1
  find "$GITHUB_WORKSPACE/.." -mindepth 1 -delete
  mkdir "$GITHUB_WORKSPACE"
  echo one > "$GITHUB_WORKSPACE/file"
  rm -r "$work/@named"
  echo note > "$work/@named"
  GITHUB_WORKSPACE="$work/other/other" next_job
  next_job
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
}

@test "the folders are back before the runner asks for a job" {
  next_job issue-1
  echo one > "$GITHUB_WORKSPACE/file"
  GITHUB_WORKSPACE="$work/other/other" next_job issue-2
  echo two > "$work/other/other/file"
  work_folder put-back "$work"
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
  [ -z "$(ls -A "$work/other/other")" ]
  # What cannot be put back is an error, so that the runner takes no job.
  work_folder use issue-1
  sudo chattr +i "$work/@named/app"
  run work_folder put-back "$work"
  sudo chattr -i "$work/@named/app"
  [ "$status" -eq 1 ]
  [[ "$output" == *"not permitted"* || "$output" == *"denied"* ]]
}

@test "a job that mixes up the folders cannot use or remove one any more" {
  next_job issue-1
  next_job
  cp -a "$work/@named/app/issue-1" "$work/@named/app/issue-2"
  rm -r "$work/@named/app/issue-1"
  mkdir "$work/@named/app/issue-1"
  for command in "use issue-1" "use issue-2" "remove issue-1" "remove issue-2"; do
    run work_folder $command
    [ "$status" -eq 1 ]
    [[ "$output" == *"mixed up"* ]]
  done
  [ -d "$work/@named/app/issue-2/app" ]
  [ "$(cat "$GITHUB_WORKSPACE/file")" = normal ]
}

# contents prints what stands in all files, also in those that wait or were set
# aside.
contents() {
  find "$work" -type f -exec cat {} + | sort
}

# one_mistake does one thing that a job can do by mistake to the folders.
one_mistake() {
  local places=(app other @named @named/app @named/other @named/app/issue-1 @named/app/issue-2
    @named/other/issue-1 @named/app/stray @set-aside)
  local one="$work/${places[RANDOM % ${#places[@]}]}" other="$work/${places[RANDOM % ${#places[@]}]}"
  case $((RANDOM % 9)) in
    0) rm -rf "$one" ;;
    1) rm -rf "$one"; mkdir -p "${one%/*}"; echo "stray $RANDOM" > "$one" ;;
    2) mkdir -p "$one"; echo "stray $RANDOM" > "$one/stray" ;;
    3) mv -T "$one" "$other" ;;
    4) [ -e "$other" ] || cp -aT "$one" "$other" ;;
    5) find "$one" -mindepth 1 -delete ;;
    6) find "$work" -mindepth 1 -delete ;;
    7) ln -s "$other" "$one" ;;
    8) rm -rf "$GITHUB_WORKSPACE"; [ $((RANDOM % 2)) -eq 0 ] || ln -s "$one/app" "$GITHUB_WORKSPACE" ;;
  esac 2> /dev/null || true
}

@test "no order of mistakes brings a job into the folder of another name, and nothing is lost when the folders are put back" {
  for round in {1..40}; do
    RANDOM=$round
    echo "round $round"
    rm -rf "$work"
    mkdir "$work"
    for job in {1..8}; do
      repository=$([ $((RANDOM % 4)) -eq 0 ] && echo other || echo app)
      export GITHUB_WORKSPACE="$work/$repository/$repository"
      name=$([ $((RANDOM % 2)) -eq 0 ] && echo "issue-$((RANDOM % 2 + 1))" || true)
      # No job begins at all while a file, or a link to nothing, lies where its
      # folder belongs.
      [ -d "$work/$repository" ] || rm -f "$work/$repository"
      before=$(contents)
      # The start can be stopped at any moment.
      if [ $((RANDOM % 2)) -eq 0 ]; then
        # Without the function, the signal reaches the program itself.
        "$BATS_FILE_TMPDIR/work-folder" put-back "$work" 3>&- &
        sleep "0.000$((RANDOM % 10))"
        kill -KILL $! 2> /dev/null || true
        wait $! || true
      fi
      work_folder put-back "$work"
      # A start that was stopped leaves nothing behind.
      [ -z "$(find "$work" -mindepth 1 -maxdepth 1 -name "@set-aside-*")" ]
      [ -z "$(find "$work/@set-aside" -mindepth 1 -maxdepth 1 -empty 2> /dev/null)" ]
      # What the link led to may have moved.
      [ -d "$work/$repository" ] || [ ! -L "$work/$repository" ] || rm "$work/$repository"
      next_job $name
      [ "$(contents)" = "$before" ]
      [ ! -L "$GITHUB_WORKSPACE" ]
      for file in $(find "$work/$repository" -name "of-*"); do
        [ "${file##*/}" = "of-$repository-${name:-normal}" ]
      done
      echo "$round $job" >> "$GITHUB_WORKSPACE/of-$repository-${name:-normal}"
      for mistake in $(seq $((RANDOM % 3))); do
        one_mistake
      done
    done
  done
}

@test "the start of the next job finishes what a stopped job left unfinished" {
  next_job issue-1
  next_job
  # A removal that was stopped, and what root made in a job container.
  sudo mkdir -p "$work/@named/app/.unfinished-1/issue-2/inside"
  sudo chown 0:0 "$work/@named" "$work/@named/app" "$work/app" "$GITHUB_WORKSPACE"
  next_job_as_root
  [ "$(ls -A "$work/@named/app")" = issue-1 ]
  owner=$(stat -c %u "$work")
  [ "$(stat -c %u "$work/@named" "$work/@named/app" "$work/app" "$GITHUB_WORKSPACE" | sort -u)" = "$owner" ]
  next_job issue-3
  [ -z "$(ls -A "$GITHUB_WORKSPACE")" ]
  next_job
  # The next job can be one of another repository, which has no named folder.
  sudo chown 0:0 "$work/@named"
  GITHUB_WORKSPACE="$work/other/other"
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
