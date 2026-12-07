#!/bin/sh
set -eu

mount_storage() {
  if [ "$1" = btrfs ]; then
    mount -t "$1" -o loop,discard,user_subvol_rm_allowed "/storage/copy-on-write-storage.$1" /storage
  else
    mount -t "$1" -o loop,discard "/storage/copy-on-write-storage.$1" /storage
  fi
}

make_storage() {
  local file=/storage/copy-on-write-storage.$1 tools
  if [ "$1" = btrfs ]; then
    tools=btrfs-progs
  else
    tools=xfsprogs
  fi
  if ! apk add --no-cache --quiet "$tools"; then
    echo "mount-copy-on-write-storage: could not install $tools," \
      "so the sandbox stops and tries again when it starts next." >&2
    exit 1
  fi
  rm -f "$file.new"
  truncate -s "$(df -Pk /storage | awk 'NR == 2 { print $2 }')K" "$file.new"
  if [ "$1" = btrfs ]; then
    mkfs.btrfs -q "$file.new"
  else
    mkfs.xfs -q -m reflink=1 "$file.new"
  fi
  mv "$file.new" "$file"
  if ! mount_storage "$1" 2> /dev/null; then
    rm -f "$file"
    return 1
  fi
}

turn_on_direct_io() {
  local device
  device=$(awk '$2 == "/storage" { device = $1 } END { print device }' /proc/self/mounts)
  if ! losetup --direct-io=on "$device"; then
    echo "mount-copy-on-write-storage: could not turn on direct I/O for the storage file," \
      "so its data may be kept twice in memory." >&2
  fi
}

for file_system in btrfs xfs; do
  if [ -f "/storage/copy-on-write-storage.$file_system" ]; then
    mount_storage "$file_system"
    turn_on_direct_io
    exit 0
  fi
done

if [ -n "$(ls -A /storage)" ]; then
  echo "mount-copy-on-write-storage: the storage is not copy-on-write, because it was first made without it." >&2
  exit 0
fi

if make_storage btrfs; then
  turn_on_direct_io
  exit 0
fi
echo "mount-copy-on-write-storage: could not make btrfs storage, so the sandbox tries XFS." >&2
if make_storage xfs; then
  turn_on_direct_io
  exit 0
fi
echo "mount-copy-on-write-storage: could not make btrfs or XFS storage, so the storage is not copy-on-write." >&2
