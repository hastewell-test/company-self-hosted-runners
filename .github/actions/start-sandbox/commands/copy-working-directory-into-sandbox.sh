#!/bin/bash
set -euo pipefail

commands_folder=$(dirname "$0")
sandbox_container_id=$(< "$commands_folder/sandbox-container-id")
owner=${1:?}
working_directory=$(realpath .)

extract_into_sandbox() {
  docker exec --interactive "$sandbox_container_id" extract-into-folder "$PWD" "$owner"
}

copy_without_credentials() {
  local file=$1
  if [[ -n ${is_copied_without_credentials[$file]:-} ]]; then
    return
  fi
  is_copied_without_credentials[$file]=yes
  mkdir --parents "$git_config_folder/files/$(dirname "$file")"
  sed --regexp-extended \
    --expression 's#(https?://)[^/@[:space:]]+@#\1#g' \
    --expression '/^[[:space:]]*extraheader[[:space:]]*=/Id' \
    "$file" > "$git_config_folder/files/$file"
  chmod --reference "$file" "$git_config_folder/files/$file"
  printf '%s\0' "$file" >> "$git_config_folder/list"
  exclude_options+=("--exclude=$file")
}

is_git_folder() {
  local folder=$1
  [[ ${folder##*/} == .git || -e $folder/commondir || -d $folder/objects && -d $folder/refs ]]
}

copy_git_configs_of_folder_without_credentials() {
  local folder=$1 file link_target
  for file in "$folder/config" "$folder/config.worktree"; do
    if [[ ! -f $file ]]; then
      continue
    fi
    if [[ -L $file ]]; then
      IFS= read -r -d '' link_target < <(realpath --zero "$file")
      if [[ $link_target == "$working_directory"/* ]]; then
        copy_without_credentials "./${link_target#"$working_directory"/}"
      fi
    else
      copy_without_credentials "$file"
    fi
  done
}

copy_git_configs_without_credentials() {
  local folder
  while IFS= read -r -d '' folder; do
    if is_git_folder "$folder"; then
      copy_git_configs_of_folder_without_credentials "$folder"
    fi
  done < <(find . '(' -name HEAD ! -type d -printf '%h\0' ')' -o '(' -name .git -type d -print0 ')')
}

copy_working_directory_into_sandbox() {
  tar --create --anchored --no-wildcards "${exclude_options[@]}" . | extract_into_sandbox
  if [[ -e $git_config_folder/list ]]; then
    tar --create --directory "$git_config_folder/files" --null --files-from "$git_config_folder/list" |
      extract_into_sandbox
  fi
}

git_config_folder=$(mktemp --directory)
trap 'rm --recursive "$git_config_folder"' EXIT
declare -A is_copied_without_credentials
exclude_options=()

copy_git_configs_without_credentials
copy_working_directory_into_sandbox
