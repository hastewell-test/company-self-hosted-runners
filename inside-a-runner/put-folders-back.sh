#!/bin/bash
# Puts the normal folder of every repository back. The last job may have left a
# folder with a name in its place, also when it was stopped in the middle. It
# runs as root, before the runner asks for a job. When it fails, the runner must
# take none.
set -euo pipefail

"$(dirname "$0")/work-folder" put-back /home/runner/_work
