FROM docker:29.10.1-dind-rootless@sha256:5e9c9ba41ba85de700f2b27e8fca05e85c05c68a5412ac7fd790b07fe039262f
USER root
RUN apk add --no-cache btrfs-progs losetup xfsprogs
USER rootless
