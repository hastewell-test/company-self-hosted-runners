#!/bin/bash
# Builds the image of the runner system for the processor of this computer, with
# the name in the argument. It needs Docker, Go, and ISOLATION, the folder with the
# files of company-isolation-blocks.
set -euo pipefail

name=${1:?the name of the image is missing}
: "${ISOLATION:?it is the folder with the files of company-isolation-blocks}"
cd "$(dirname "$0")/.."
parts=$(mktemp -d)
trap 'rm -rf "$parts"' EXIT

# The container of a runner and a machine run these files as other users.
umask 022
programs="$parts/programs"
mkdir -p "$programs/inside-a-runner" "$programs/isolation"
install -m 755 inside-a-runner/*.sh "$programs/inside-a-runner"
export CGO_ENABLED=0
go build -trimpath -o "$programs/inside-a-runner/work-folder" ./cmd/work-folder
go build -trimpath -o "$programs/runner-system" ./cmd/runner-system
cp -R "$ISOLATION/machine" "$ISOLATION/network-rule" "$programs/isolation"
chmod -R a+rX "$programs"

# The basic environment travels in the image as a file, so a person fetches only
# one image.
docker build --quiet --tag basic-environment images/basic-environment >/dev/null
docker save --output "$parts/basic-environment.tar" basic-environment
docker image rm basic-environment >/dev/null
chmod 644 "$parts/basic-environment.tar"

docker build --quiet --file images/runner-system/Dockerfile --tag "$name" "$parts"
