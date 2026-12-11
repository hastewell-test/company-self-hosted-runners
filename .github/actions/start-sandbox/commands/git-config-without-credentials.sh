#!/bin/bash
set -euo pipefail

sed --regexp-extended \
  --expression 's#(https?://)[^/@[:space:]]+@#\1#g' \
  --expression '/^[[:space:]]*extraheader[[:space:]]*=/Id'
