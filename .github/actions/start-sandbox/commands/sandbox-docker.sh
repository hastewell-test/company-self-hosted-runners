#!/bin/bash
set -euo pipefail

commands_folder=$(dirname "$0")
sandbox_container_id=$(< "$commands_folder/sandbox-container-id")

exec docker exec --interactive "$sandbox_container_id" docker "$@"
