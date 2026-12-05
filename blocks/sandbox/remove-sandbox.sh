#!/bin/sh
set -eu

remove_project() {
  local filter=label=com.docker.compose.project=$1
  docker ps --all --quiet --filter "$filter" | xargs --no-run-if-empty docker rm --force --volumes > /dev/null
  docker network ls --quiet --filter "$filter" | xargs --no-run-if-empty docker network rm > /dev/null
  docker volume ls --quiet --filter "$filter" | xargs --no-run-if-empty docker volume rm > /dev/null
}

for project_name in "$@"; do
  remove_project "$project_name"
done
