#!/bin/sh
set -eu

storage_folder=/storage
storage_file_start=$storage_folder/copy-on-write-storage
size_probe_file=$storage_file_start.size-probe
full_copies_choice_file=$storage_folder/full-copies-chosen-on-kernel
unfinished_full_copies_choice_file=$full_copies_choice_file.new
preparation_folder=/run/copy-on-write-storage
xfs_options_folder=/usr/share/xfsprogs/mkfs
file_systems="btrfs xfs"
needed_tools="mkfs.btrfs btrfs mkfs.xfs xfs_growfs losetup"

log() {
  echo "mount-copy-on-write-storage: $*" >&2
}

log_when_the_start_stops() {
  local exit_code=$?
  if [ "$exit_code" -ne 0 ]; then
    log "could not prepare the copy-on-write storage, so the sandbox does not start; its next start tries again."
  fi
}

run_quietly() {
  local output
  if ! output=$("$@" 2>&1); then
    echo "$output" >&2
    return 1
  fi
}

name_of() {
  local file_system=$1
  case $file_system in
    btrfs) echo btrfs ;;
    xfs) echo XFS ;;
  esac
}

losetup_can_turn_on_direct_io() {
  losetup --help 2>&1 | grep -q -e --direct-io
}

fail_unless_tools_are_there() {
  local tool
  for tool in $needed_tools; do
    if ! command -v "$tool" > /dev/null; then
      log "the setting USES_COPY_ON_WRITE_STORAGE is yes, but the image has no $tool, which copy-on-write storage needs."
      exit 1
    fi
  done
  if ! losetup_can_turn_on_direct_io; then
    log "the setting USES_COPY_ON_WRITE_STORAGE is yes, but the image's losetup cannot turn on direct I/O," \
      "which copy-on-write storage needs."
    exit 1
  fi
  if ! xfs_options_files_are_there; then
    log "the setting USES_COPY_ON_WRITE_STORAGE is yes, but the image has none of mkfs.xfs's options files" \
      "for long-term kernels ($xfs_options_folder/lts_*.conf), which copy-on-write storage needs."
    exit 1
  fi
}

xfs_options_files_are_there() {
  local options_file
  for options_file in "$xfs_options_folder"/lts_*.conf; do
    if [ -f "$options_file" ]; then
      return 0
    fi
  done
  return 1
}

storage_file_of() {
  local file_system=$1
  echo "$storage_file_start.$file_system"
}

unfinished_storage_file_of() {
  local file_system=$1
  echo "$(storage_file_of "$file_system").new"
}

release_loop_devices_left_on() {
  local file=$1 device
  for device in $(losetup --noheadings --output NAME --associated "$file"); do
    release_loop_device_once_unused "$device"
  done
}

remove_what_an_unfinished_start_left() {
  local file_system file
  for file_system in $file_systems; do
    for file in "$(storage_file_of "$file_system")" "$(unfinished_storage_file_of "$file_system")"; do
      if [ -f "$file" ]; then
        release_loop_devices_left_on "$file"
      fi
    done
    rm -f "$(unfinished_storage_file_of "$file_system")"
  done
  rm -f "$size_probe_file" "$unfinished_full_copies_choice_file"
}

existing_storage_file_system() {
  local file_system
  for file_system in $file_systems; do
    if [ -f "$(storage_file_of "$file_system")" ]; then
      echo "$file_system"
      return
    fi
  done
}

size_of_backing_file_system_in_kib() {
  df -Pk "$storage_folder" | awk 'NR == 2 { print $2; found = 1 } END { exit !found }'
}

size_in_kib_of() {
  local file=$1 size_in_bytes
  size_in_bytes=$(stat -c %s "$file") || return 1
  echo $((size_in_bytes / 1024))
}

make_size_probe() {
  truncate -s 0 "$size_probe_file"
}

remove_size_probe() {
  rm -f "$size_probe_file"
}

backing_file_system_answer_for_size() {
  local size=$1 output
  if output=$(truncate -s "${size}K" "$size_probe_file" 2>&1); then
    echo accepted
    return
  fi
  case $output in
    *"File too large"*) echo refused ;;
    *)
      echo "$output" >&2
      return 1
      ;;
  esac
}

largest_size_accepted_in_kib() {
  local wanted_size=$1 accepted=0 refused middle answer
  answer=$(backing_file_system_answer_for_size "$wanted_size") || return 1
  if [ "$answer" = accepted ]; then
    echo "$wanted_size"
    return
  fi
  refused=$wanted_size
  while [ $((refused - accepted)) -gt 1 ]; do
    middle=$(((accepted + refused) / 2))
    answer=$(backing_file_system_answer_for_size "$middle") || return 1
    if [ "$answer" = accepted ]; then
      accepted=$middle
    else
      refused=$middle
    fi
  done
  if [ "$accepted" -eq 0 ]; then
    log "the file system of the storage's volume accepts no storage file of any size."
    return 1
  fi
  log "the file system of the storage's volume accepts no file larger than $accepted KiB," \
    "so the storage file is smaller than its volume ($wanted_size KiB)."
  echo "$accepted"
}

storage_file_size_in_kib() {
  local backing_size size
  backing_size=$(size_of_backing_file_system_in_kib) || return 1
  make_size_probe || return 1
  size=$(largest_size_accepted_in_kib "$backing_size") || return 1
  remove_size_probe || return 1
  echo "$size"
}

mount_options_of() {
  local file_system=$1
  case $file_system in
    btrfs) echo discard,user_subvol_rm_allowed ;;
    xfs) echo discard ;;
  esac
}

attach_loop_device() {
  local file=$1
  losetup --find --show "$file"
}

release_loop_device_once_unused() {
  local device=$1
  losetup --detach "$device"
}

make_preparation_folder() {
  mkdir -p "$preparation_folder"
}

remove_preparation_folder() {
  rmdir "$preparation_folder"
}

mount_for_preparation() {
  local file_system=$1 device=$2
  mount -t "$file_system" -o "$(mount_options_of "$file_system")" "$device" "$preparation_folder"
}

kernel_has_file_system() {
  local file_system=$1
  awk -v file_system="$file_system" '$NF == file_system { found = 1 } END { exit !found }' /proc/filesystems
}

version_number_of() {
  local version=$1 major minor
  major=${version%%.*}
  minor=${version#*.}
  minor=${minor%%[!0-9]*}
  echo $((major * 1000 + minor))
}

xfs_options_file_for_this_kernel() {
  local kernel_release kernel_version options_file options_version
  local newest_fitting_file="" newest_fitting_version=0 oldest_file="" oldest_version=0
  kernel_release=$(uname -r) || return 1
  kernel_version=$(version_number_of "$kernel_release") || return 1
  for options_file in "$xfs_options_folder"/lts_*.conf; do
    options_version=$(version_number_of "${options_file##*/lts_}") || return 1
    if [ "$options_version" -le "$kernel_version" ] && [ "$options_version" -gt "$newest_fitting_version" ]; then
      newest_fitting_file=$options_file
      newest_fitting_version=$options_version
    fi
    if [ -z "$oldest_file" ] || [ "$options_version" -lt "$oldest_version" ]; then
      oldest_file=$options_file
      oldest_version=$options_version
    fi
  done
  echo "${newest_fitting_file:-$oldest_file}"
}

with_reflink_on() {
  local options_file=$1
  sed 's/^reflink=.*/reflink=1/' "$options_file"
}

make_xfs() {
  local file=$1 options_file options
  options_file=$(xfs_options_file_for_this_kernel) || return 1
  options=$(with_reflink_on "$options_file") || return 1
  printf '%s\n' "$options" | run_quietly mkfs.xfs -q -c options=/dev/stdin "$file"
}

make_file_system() {
  local file_system=$1 file=$2
  case $file_system in
    btrfs) mkfs.btrfs -q "$file" ;;
    xfs) make_xfs "$file" ;;
  esac
}

grow_file_system_to_its_file() {
  local file_system=$1
  case $file_system in
    btrfs) run_quietly btrfs filesystem resize max "$preparation_folder" ;;
    xfs) run_quietly xfs_growfs -d "$preparation_folder" ;;
  esac
}

turn_on_direct_io() {
  local device=$1
  if ! losetup --direct-io=on "$device"; then
    log "could not turn on direct I/O for the storage file, so its data may be kept twice in memory."
  fi
}

put_prepared_storage_in_use() {
  local device=$1
  mount --bind "$preparation_folder" "$storage_folder"
  umount "$preparation_folder"
  remove_preparation_folder
  turn_on_direct_io "$device"
}

grow_storage_file() {
  local file=$1 size wanted_size
  size=$(size_in_kib_of "$file")
  wanted_size=$(storage_file_size_in_kib)
  if [ "$wanted_size" -gt "$size" ]; then
    truncate -s "${wanted_size}K" "$file"
    sync "$file"
    log "grew the storage file from $size KiB to $wanted_size KiB, because its volume can now hold a larger file."
  fi
}

use_existing_storage() {
  local file_system=$1 file device
  file=$(storage_file_of "$file_system")
  grow_storage_file "$file"
  make_preparation_folder
  device=$(attach_loop_device "$file")
  if ! mount_for_preparation "$file_system" "$device"; then
    release_loop_device_once_unused "$device"
    if kernel_has_file_system "$file_system"; then
      log "could not mount the $(name_of "$file_system") storage file, although the kernel has $(name_of "$file_system")."
    else
      log "could not mount the $(name_of "$file_system") storage file, because the kernel has no $(name_of "$file_system")."
    fi
    exit 1
  fi
  release_loop_device_once_unused "$device"
  grow_file_system_to_its_file "$file_system"
  put_prepared_storage_in_use "$device"
}

make_unfinished_storage_file() {
  local file_system=$1 size=$2 file
  file=$(unfinished_storage_file_of "$file_system")
  truncate -s "${size}K" "$file"
  make_file_system "$file_system" "$file"
  sync "$file"
}

finish_storage_file() {
  local file_system=$1
  mv "$(unfinished_storage_file_of "$file_system")" "$(storage_file_of "$file_system")"
  sync "$storage_folder"
}

stop_when_the_kernel_has() {
  local file_system=$1
  if kernel_has_file_system "$file_system"; then
    log "could not mount the new $(name_of "$file_system") storage file, although the kernel has $(name_of "$file_system")."
    exit 1
  fi
}

remove_unfinished_storage_file() {
  local file_system=$1
  rm -f "$(unfinished_storage_file_of "$file_system")"
}

record_full_copies_choice() {
  uname -r > "$unfinished_full_copies_choice_file"
  sync "$unfinished_full_copies_choice_file"
  mv "$unfinished_full_copies_choice_file" "$full_copies_choice_file"
  sync "$storage_folder"
}

use_full_copies() {
  record_full_copies_choice
  log "the storage makes full copies instead of copy-on-write copies, because the kernel has neither btrfs nor XFS," \
    "and it stays so for as long as its volume exists."
}

make_and_use_new_storage() {
  local size file_system device file_system_the_kernel_lacks=""
  size=$(storage_file_size_in_kib)
  make_preparation_folder
  for file_system in $file_systems; do
    if [ -n "$file_system_the_kernel_lacks" ]; then
      log "the kernel has no $(name_of "$file_system_the_kernel_lacks"), so the storage tries $(name_of "$file_system")."
    fi
    make_unfinished_storage_file "$file_system" "$size"
    device=$(attach_loop_device "$(unfinished_storage_file_of "$file_system")")
    if mount_for_preparation "$file_system" "$device"; then
      release_loop_device_once_unused "$device"
      finish_storage_file "$file_system"
      put_prepared_storage_in_use "$device"
      return
    fi
    release_loop_device_once_unused "$device"
    stop_when_the_kernel_has "$file_system"
    remove_unfinished_storage_file "$file_system"
    file_system_the_kernel_lacks=$file_system
  done
  remove_preparation_folder
  use_full_copies
}

keep_full_copies_chosen_earlier() {
  local kernel_release
  kernel_release=$(cat "$full_copies_choice_file")
  log "the storage makes full copies instead of copy-on-write copies, because the kernel ($kernel_release)" \
    "had neither btrfs nor XFS when the storage was first made, and it stays so for as long as its volume exists."
}

keep_storage_made_without_copy_on_write() {
  log "the storage makes full copies instead of copy-on-write copies," \
    "because it was first made without copy-on-write, and it stays so for as long as its volume exists."
}

prepare_copy_on_write_storage() {
  local file_system storage_folder_contents
  fail_unless_tools_are_there
  remove_what_an_unfinished_start_left
  file_system=$(existing_storage_file_system)
  if [ -n "$file_system" ]; then
    use_existing_storage "$file_system"
    return
  fi
  if [ -f "$full_copies_choice_file" ]; then
    keep_full_copies_chosen_earlier
    return
  fi
  storage_folder_contents=$(ls -A "$storage_folder")
  if [ -z "$storage_folder_contents" ]; then
    make_and_use_new_storage
  else
    keep_storage_made_without_copy_on_write
  fi
}

trap log_when_the_start_stops EXIT
prepare_copy_on_write_storage
