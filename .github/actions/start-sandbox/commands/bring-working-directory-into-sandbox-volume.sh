#!/bin/bash
set -euo pipefail

commands_folder=$(cd "$(dirname "$0")" && pwd)
sandbox_container_id=$(< "$commands_folder/sandbox-container-id")
volume=${1:?}
owner=${2:?}
working_directory=$(realpath .)
volume_tools_image_path=$commands_folder/volume-tools-image
state_folder=$commands_folder/working-directories-in-volumes/$volume
noted_working_directory_path=$state_folder/working-directory
listing_path=$state_folder/listing
git_configs_path=$state_folder/git-configs
paths_to_send_again_path=$state_folder/paths-to-send-again
sent_files_folder=$state_folder/sent-files
listing_format='%y %m %s %T@ %C@ %i %p\0'
fields_before_path_in_listing='\([^ ]* \)\{6\}'
fields_before_path_in_listing_line='* * * * * * '

log() {
  echo "bring-working-directory-into-sandbox-volume: $*" >&2
}

fail_unless_arguments_are_valid() {
  if [[ ! $volume =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]]; then
    log "the volume name $volume is not a name that Docker takes for a volume."
    exit 1
  fi
  if [[ ! $owner =~ ^[0-9]+:[0-9]+$ ]]; then
    log "the owner is not a user ID and a group ID such as 1000:1000: $owner"
    exit 1
  fi
}

sandbox_docker() {
  "$commands_folder/sandbox-docker" "$@"
}

sorted() {
  LC_ALL=C sort --zero-terminated --unique "$@"
}

only_in_first() {
  LC_ALL=C comm --zero-terminated -23 "$1" "$2"
}

in_both() {
  LC_ALL=C comm --zero-terminated -12 "$1" "$2"
}

paths_of_listing_lines() {
  sed --null-data "s/^$fields_before_path_in_listing//"
}

in_folder() {
  local folder=$1
  shift
  (cd "$folder" && "$@")
}

wait_for_volume_turn() {
  mkdir --parents "$state_folder"
  exec {volume_lock}> "$state_folder/lock"
  flock "$volume_lock"
}

fail_unless_working_directory_is_the_noted_one() {
  if [[ ! -e $noted_working_directory_path ]]; then
    printf '%s\n' "$working_directory" > "$noted_working_directory_path"
  elif [[ $(< "$noted_working_directory_path") != "$working_directory" ]]; then
    log "the volume $volume holds the working directory $(< "$noted_working_directory_path"), not $working_directory."
    exit 1
  fi
}

remove_call_folder() {
  if [[ -n $call_folder ]]; then
    rm --recursive --force "$call_folder"
  fi
}

make_call_folder() {
  rm --recursive --force "$state_folder"/call.*
  call_folder=$(mktemp --directory "$state_folder/call.XXXXXX")
  mkdir "$call_folder/instructions" "$call_folder/instructions/bases"
  touch "$call_folder/merge-steps"
}

find_volume_tools_image() {
  if [[ ! -s $volume_tools_image_path ]]; then
    docker exec "$sandbox_container_id" make-volume-tools-image > "$volume_tools_image_path.new"
    mv "$volume_tools_image_path.new" "$volume_tools_image_path"
  fi
  volume_tools_image=$(< "$volume_tools_image_path")
}

make_volume_on_first_call() {
  if [[ ! -e $listing_path ]]; then
    sandbox_docker volume create "$volume" > /dev/null
    rm --recursive --force "$sent_files_folder"
    : > "$listing_path"
    : > "$git_configs_path"
    : > "$paths_to_send_again_path"
  fi
  mkdir --parents "$sent_files_folder"
}

time_just_before() {
  local time=$1 seconds nanoseconds
  seconds=${time%.*}
  nanoseconds=${time#*.}
  nanoseconds=$((10#${nanoseconds:0:9} - 1))
  if (( nanoseconds < 0 )); then
    seconds=$((seconds - 1))
    nanoseconds=999999999
  fi
  printf '%s.%09d' "$seconds" "$nanoseconds"
}

take_listing() {
  local listing_start
  touch "$call_folder/listing-start"
  listing_start=$(find "$call_folder/listing-start" -printf '%T@')
  touch --date "@$(time_just_before "$listing_start")" "$call_folder/just-before-listing-start"
  find . ! -type s -printf "$listing_format" | sorted > "$call_folder/listing"
}

is_git_folder() {
  local folder=$1
  [[ ${folder##*/} == .git || -e $folder/commondir || -d $folder/objects && -d $folder/refs ]]
}

note_git_configs_of_folder() {
  local folder=$1 file link_target
  for file in "$folder/config" "$folder/config.worktree"; do
    if [[ ! -f $file ]]; then
      continue
    fi
    if [[ -L $file ]]; then
      IFS= read -r -d '' link_target < <(realpath --zero "$file")
      if [[ $link_target == "$working_directory"/* ]]; then
        printf '%s\0' "./${link_target#"$working_directory"/}" >> "$call_folder/git-configs"
      fi
    else
      printf '%s\0' "$file" >> "$call_folder/git-configs"
    fi
  done
}

find_git_folders_and_their_configs() {
  local folder
  : > "$call_folder/git-folders"
  : > "$call_folder/git-configs"
  while IFS= read -r -d '' folder; do
    if is_git_folder "$folder"; then
      printf '%s\0' "$folder" >> "$call_folder/git-folders"
      note_git_configs_of_folder "$folder"
    fi
  done < <(find . '(' -name HEAD ! -type d -printf '%h\0' ')' -o '(' -name .git -type d -print0 ')' | sorted)
  sorted --output "$call_folder/git-configs" "$call_folder/git-configs"
  xargs --null --no-run-if-empty sh -c 'find "$@" -mindepth 1 ! -type s -print0 2> /dev/null || true' sh \
    < "$call_folder/git-folders" | sorted > "$call_folder/paths-in-git-folders"
}

listing_lines_now() {
  xargs --null --no-run-if-empty sh -c '
    listing_format=$1
    shift
    find "$@" -maxdepth 0 -printf "$listing_format" 2> /dev/null || true
  ' sh "$listing_format" | sorted
}

paths_that_differ_from_changed_lines() {
  local paths_file=$1
  listing_lines_now < "$paths_file" > "$call_folder/lines-now"
  in_both "$paths_file" "$call_folder/changed-paths" | listing_lines_of_changed_paths |
    only_in_first - "$call_folder/lines-now" | paths_of_listing_lines | sorted
}

listing_lines_of_changed_paths() {
  local -A is_wanted=()
  local path line
  while IFS= read -r -d '' path; do
    is_wanted[$path]=yes
  done
  while IFS= read -r -d '' line; do
    if [[ -n ${is_wanted[${line#$fields_before_path_in_listing_line}]:-} ]]; then
      printf '%s\0' "$line"
    fi
  done < "$call_folder/changed-lines"
}

paths_whose_kind_of_sending_changed() {
  cat "$git_configs_path" "$call_folder/git-configs" | LC_ALL=C sort --zero-terminated |
    uniq --zero-terminated --unique
}

find_changes_since_last_call() {
  only_in_first "$call_folder/listing" "$listing_path" > "$call_folder/changed-lines"
  paths_of_listing_lines < "$call_folder/changed-lines" | sorted > "$call_folder/changed-paths"
  paths_whose_kind_of_sending_changed | cat - "$paths_to_send_again_path" | sorted |
    only_in_first - "$call_folder/changed-paths" > "$call_folder/unchanged-paths-to-send"
  if [[ -s $call_folder/unchanged-paths-to-send ]]; then
    listing_lines_now < "$call_folder/unchanged-paths-to-send" |
      cat - "$call_folder/changed-lines" | sorted --output "$call_folder/changed-lines"
    paths_of_listing_lines < "$call_folder/changed-lines" | sorted > "$call_folder/changed-paths"
  fi
  only_in_first "$listing_path" "$call_folder/listing" | paths_of_listing_lines | sorted |
    only_in_first - "$call_folder/changed-paths" > "$call_folder/removed-paths"
}

sort_changed_paths_by_how_they_are_sent() {
  grep --null-data '^f ' "$call_folder/changed-lines" | paths_of_listing_lines | sorted \
    > "$call_folder/changed-files" || true
  only_in_first "$call_folder/changed-paths" "$call_folder/changed-files" > "$call_folder/changed-other-entries"
  in_both "$call_folder/changed-files" "$call_folder/git-configs" > "$call_folder/git-configs-to-send"
  only_in_first "$call_folder/changed-files" "$call_folder/git-configs-to-send" |
    in_both - "$call_folder/paths-in-git-folders" > "$call_folder/git-data-files-to-send"
  only_in_first "$call_folder/changed-files" "$call_folder/git-configs-to-send" |
    only_in_first - "$call_folder/git-data-files-to-send" > "$call_folder/files-to-send"
  cat "$call_folder/changed-other-entries" "$call_folder/git-data-files-to-send" | sorted \
    > "$call_folder/entries-sent-from-working-directory"
}

list_sent_files() {
  in_folder "$sent_files_folder" find . -mindepth 1 -type f -print0 | sorted > "$call_folder/sent-files"
  in_folder "$sent_files_folder" find . -mindepth 1 -type d -print0 | sorted > "$call_folder/sent-folders"
}

keep_sent_versions_as_merge_bases() {
  local rule=$1 paths_file=$2 path merge_count
  merge_count=$(find "$call_folder/instructions/bases" -mindepth 1 -printf . | wc --chars)
  while IFS= read -r -d '' path; do
    merge_count=$((merge_count + 1))
    ln "$sent_files_folder/$path" "$call_folder/instructions/bases/$merge_count"
    printf '%s\0%s\0%s\0%s\0' merge "$merge_count" "$rule" "$path" >> "$call_folder/merge-steps"
  done < <(in_both "$paths_file" "$call_folder/sent-files")
}

remove_kept_copies() {
  in_folder "$sent_files_folder" xargs --null --no-run-if-empty rm --recursive --force
}

forget_files_that_are_no_longer_sent() {
  {
    cat "$call_folder/removed-paths"
    cat "$call_folder/entries-sent-from-working-directory" | in_both - "$call_folder/sent-files"
    cat "$call_folder/files-to-send" "$call_folder/git-configs-to-send" | sorted | in_both - "$call_folder/sent-folders"
  } | sorted | remove_kept_copies
}

fail_unless_each_file_was_kept_or_has_changed() {
  local paths_file=$1 path
  local -A has_changed=()
  while IFS= read -r -d '' path; do
    has_changed[$path]=yes
  done < <(paths_that_differ_from_changed_lines "$paths_file")
  while IFS= read -r -d '' path; do
    if [[ ! -f $sent_files_folder/$path && -z ${has_changed[$path]:-} ]]; then
      log "could not keep a copy of $path in $sent_files_folder."
      exit 1
    fi
  done < "$paths_file"
}

keep_copies_of_files_to_send() {
  if
    ! xargs --null --no-run-if-empty cp --reflink=auto --preserve=mode,timestamps,links --remove-destination \
      --parents --target-directory "$sent_files_folder" < "$call_folder/files-to-send"
  then
    fail_unless_each_file_was_kept_or_has_changed "$call_folder/files-to-send"
  fi
}

keep_git_configs_without_credentials() {
  local path
  while IFS= read -r -d '' path; do
    mkdir --parents "$sent_files_folder/$(dirname "$path")"
    rm --force "$sent_files_folder/$path"
    if
      "$commands_folder/git-config-without-credentials" < "$path" > "$sent_files_folder/$path" &&
        chmod --reference "$path" "$sent_files_folder/$path" && touch --reference "$path" "$sent_files_folder/$path"
    then
      continue
    fi
    rm --force "$sent_files_folder/$path"
    if [[ -z $(paths_that_differ_from_changed_lines <(printf '%s\0' "$path")) ]]; then
      log "could not keep a copy of $path without credentials in $sent_files_folder."
      exit 1
    fi
  done < "$call_folder/git-configs-to-send"
}

list_kept_files_to_send() {
  cat "$call_folder/files-to-send" "$call_folder/git-configs-to-send" | sorted |
    in_folder "$sent_files_folder" xargs --null --no-run-if-empty sh -c '
      find "$@" -maxdepth 0 -type f -print0 2> /dev/null || true
    ' sh > "$call_folder/files-sent-from-kept-copies"
}

parent_folders_of_changed_paths() {
  local -a lists=("$call_folder/changed-paths")
  local level=0
  while [[ -s ${lists[level]} ]]; do
    grep --null-data / "${lists[level]}" | sed --null-data 's|/[^/]*$||' | grep --null-data --invert-match '^\.$' |
      sorted > "$call_folder/parent-folders-$((level + 1))" || true
    level=$((level + 1))
    lists+=("$call_folder/parent-folders-$level")
  done
  cat "${lists[@]:1}" | sorted
}

write_remove_steps() {
  sorted --reverse "$call_folder/removed-paths" | sed --null-data 's/^/remove\x00/' > "$call_folder/remove-steps"
}

folder_steps_of_listed_folders() {
  local -A mode_of_folder=()
  local path line mode
  while IFS= read -r -d '' line; do
    mode=${line#d }
    mode_of_folder[${line#$fields_before_path_in_listing_line}]=${mode%% *}
  done < <(grep --null-data '^d ' "$call_folder/listing")
  while IFS= read -r -d '' path; do
    if [[ -n ${mode_of_folder[$path]:-} ]]; then
      printf '%s\0%s\0%s\0' folder "${mode_of_folder[$path]}" "$path"
    fi
  done
}

write_folder_steps() {
  parent_folders_of_changed_paths | folder_steps_of_listed_folders > "$call_folder/folder-steps"
}

write_write_steps() {
  sed --null-data \
    --expression 's/^[^dfl] /o /' \
    --expression 's/^\([dflo]\) \([^ ]* \)\{5\}/write\x00\1\x00/' \
    "$call_folder/changed-lines" > "$call_folder/write-steps"
}

write_instructions() {
  write_remove_steps
  write_folder_steps
  write_write_steps
  cat "$call_folder/remove-steps" "$call_folder/folder-steps" "$call_folder/merge-steps" \
    "$call_folder/write-steps" > "$call_folder/instructions/steps"
  tar --create --directory "$call_folder/instructions" --file "$call_folder/instructions.tar" steps bases
}

some_entry_from_working_directory_has_changed() {
  [[ -n $(paths_that_differ_from_changed_lines "$call_folder/entries-sent-from-working-directory") ]]
}

fail_if_entry_from_working_directory_is_unreadable() {
  local path
  while IFS= read -r -d '' path; do
    if [[ ! -L $path && ( -f $path && ! -r $path || -d $path && ! ( -r $path && -x $path ) ) ]]; then
      log "could not send $path, because the runner user cannot read it."
      exit 1
    fi
  done < "$call_folder/entries-sent-from-working-directory"
}

entries_to_write() {
  local exit_code=0 exit_code_when_file_changed=1 exit_code_when_file_failed=2
  tar --create --null --no-recursion --warning=no-file-changed \
    --owner ":${owner%:*}" --group ":${owner#*:}" --numeric-owner \
    --directory "$sent_files_folder" --files-from "$call_folder/files-sent-from-kept-copies" \
    --directory "$working_directory" --files-from "$call_folder/entries-sent-from-working-directory" ||
    exit_code=$?
  if (( exit_code == exit_code_when_file_failed )) && some_entry_from_working_directory_has_changed; then
    fail_if_entry_from_working_directory_is_unreadable
  elif (( exit_code != 0 && exit_code != exit_code_when_file_changed )); then
    exit "$exit_code"
  fi
}

bring_changes_into_volume() {
  {
    stat --format '%s' "$call_folder/instructions.tar"
    cat "$call_folder/instructions.tar"
    entries_to_write
  } |
    sandbox_docker run --rm --interactive --pull never --network none --read-only --user 0:0 \
      --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER --cap-add FSETID \
      --security-opt no-new-privileges --env HOME=/nonexistent --env GIT_CONFIG_NOSYSTEM=1 \
      --env GIT_CONFIG_GLOBAL=/dev/null \
      --mount "type=volume,source=$volume,target=/volume" --mount type=volume,target=/scratch \
      --entrypoint sh "$volume_tools_image" /bring-changes-into-volume "$owner"
}

paths_that_changed_while_sent() {
  paths_that_differ_from_changed_lines "$call_folder/changed-paths"
  xargs --null --no-run-if-empty sh -c '
    newer_than=$1
    shift
    find "$@" -maxdepth 0 "(" -newer "$newer_than" -o -cnewer "$newer_than" ")" -print0 2> /dev/null || true
  ' sh "$call_folder/just-before-listing-start" < "$call_folder/changed-paths"
}

note_what_was_sent() {
  paths_that_changed_while_sent | sorted > "$paths_to_send_again_path.new"
  cp "$call_folder/git-configs" "$git_configs_path"
  mv "$paths_to_send_again_path.new" "$paths_to_send_again_path"
  mv "$call_folder/listing" "$listing_path"
}

bring_changes() {
  rm --force "$listing_path"
  sort_changed_paths_by_how_they_are_sent
  list_sent_files
  keep_sent_versions_as_merge_bases union "$call_folder/git-configs-to-send"
  keep_sent_versions_as_merge_bases theirs "$call_folder/files-to-send"
  forget_files_that_are_no_longer_sent
  keep_copies_of_files_to_send
  keep_git_configs_without_credentials
  list_kept_files_to_send
  write_instructions
  bring_changes_into_volume
}

fail_unless_arguments_are_valid
wait_for_volume_turn
fail_unless_working_directory_is_the_noted_one
call_folder=""
trap remove_call_folder EXIT
make_call_folder
find_volume_tools_image
make_volume_on_first_call
take_listing
find_git_folders_and_their_configs
find_changes_since_last_call
if [[ -s $call_folder/changed-paths || -s $call_folder/removed-paths ]]; then
  bring_changes
fi
note_what_was_sent
