#!/bin/sh
set -eu

owner=${1:?}
volume=/volume
instructions_folder=/scratch/instructions
merges_list=/scratch/merges
links_list=/scratch/links
sandbox_versions_folder=/scratch/sandbox-versions
merged_versions_folder=/scratch/merged-versions

log() {
  echo "bring-changes-into-volume: $1" >&2
}

read_instructions() {
  local instructions_size
  read -r instructions_size
  mkdir "$instructions_folder"
  dd bs=65536 iflag=fullblock,count_bytes count="$instructions_size" 2> /dev/null |
    tar -x -C "$instructions_folder"
}

is_real_folder() {
  [ -d "$1" ] && [ ! -L "$1" ]
}

find_type_in_volume() {
  if [ -L "$1" ]; then
    type_in_volume=l
  elif [ -d "$1" ]; then
    type_in_volume=d
  elif [ -f "$1" ]; then
    type_in_volume=f
  elif [ -e "$1" ]; then
    type_in_volume=o
  else
    type_in_volume=""
  fi
}

parent_folders_are_real() {
  local path=${1#./} reached=$volume name
  while [ "${path#*/}" != "$path" ]; do
    name=${path%%/*}
    path=${path#*/}
    reached=$reached/$name
    is_real_folder "$reached" || return 1
  done
}

remove_entry() {
  if is_real_folder "$1"; then
    rm -rf "$1"
  else
    rm -f "$1"
  fi
}

remove_removed_entry() {
  local path=$1
  parent_folders_are_real "$path" || return 0
  if is_real_folder "$volume/$path"; then
    rmdir "$volume/$path" 2> /dev/null || true
  else
    rm -f "$volume/$path"
  fi
}

make_parent_folder() {
  local mode=$1 path=$2
  if is_real_folder "$volume/$path"; then
    return
  fi
  rm -f "$volume/$path"
  mkdir "$volume/$path"
  chown "$owner" "$volume/$path"
  chmod "$mode" "$volume/$path"
}

keep_sandbox_version_to_merge() {
  local number=$1 rule=$2 path=$3
  parent_folders_are_real "$path" || return 0
  find_type_in_volume "$volume/$path"
  if [ "$type_in_volume" = f ] && ! cmp -s "$volume/$path" "$instructions_folder/bases/$number"; then
    cp "$volume/$path" "$sandbox_versions_folder/$number"
    printf '%s\0%s\0%s\0' "$number" "$rule" "$path" >> "$merges_list"
  fi
}

clear_place_of_written_entry() {
  local type=$1 path=$2
  parent_folders_are_real "$path" || return 0
  find_type_in_volume "$volume/$path"
  if [ -n "$type_in_volume" ] && ! { [ "$type" = d ] && [ "$type_in_volume" = d ]; }; then
    remove_entry "$volume/$path"
  fi
  if [ "$type" = l ]; then
    printf '%s\0' "$path" >> "$links_list"
  fi
}

follow_instructions_before_writing() {
  local kind path type mode number rule
  mkdir "$sandbox_versions_folder" "$merged_versions_folder"
  : > "$merges_list"
  : > "$links_list"
  while IFS= read -r -d '' kind; do
    case $kind in
      remove)
        IFS= read -r -d '' path
        remove_removed_entry "$path"
        ;;
      folder)
        IFS= read -r -d '' mode && IFS= read -r -d '' path
        make_parent_folder "$mode" "$path"
        ;;
      merge)
        IFS= read -r -d '' number && IFS= read -r -d '' rule && IFS= read -r -d '' path
        keep_sandbox_version_to_merge "$number" "$rule" "$path"
        ;;
      write)
        IFS= read -r -d '' type && IFS= read -r -d '' path
        clear_place_of_written_entry "$type" "$path"
        ;;
      *)
        log "the instructions hold an unknown kind of step: $kind"
        exit 1
        ;;
    esac
  done < "$instructions_folder/steps"
}

write_entries() {
  tar -x -C "$volume"
}

give_written_links_to_owner() {
  local path
  while IFS= read -r -d '' path; do
    if parent_folders_are_real "$path" && [ -L "$volume/$path" ]; then
      chown -h "$owner" "$volume/$path"
    fi
  done < "$links_list"
}

merge_sandbox_versions() {
  local number rule path
  while IFS= read -r -d '' number && IFS= read -r -d '' rule && IFS= read -r -d '' path; do
    find_type_in_volume "$volume/$path"
    if
      parent_folders_are_real "$path" && [ "$type_in_volume" = f ] &&
        git merge-file --stdout "--$rule" "$sandbox_versions_folder/$number" "$instructions_folder/bases/$number" \
          "$volume/$path" > "$merged_versions_folder/$number" 2> /dev/null
    then
      cat "$merged_versions_folder/$number" > "$volume/$path"
    fi
  done < "$merges_list"
}

umask 000
read_instructions
follow_instructions_before_writing
write_entries
give_written_links_to_owner
merge_sandbox_versions
