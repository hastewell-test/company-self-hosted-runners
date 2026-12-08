#!/bin/sh
set -eu

leftovers_label=${1:?}
kept_label=${2:-}
kept_label_key=${kept_label%%=*}
kept_label_value=${kept_label#*=}
sandbox_block_folder=$(dirname "$0")

format_with_project_and_kept_label() {
  printf '{{ .ID }}|{{ .Label "com.docker.compose.project" }}|{{ .Label "%s" }}' "$kept_label_key"
}

is_kept() {
  local value_of_kept_label="$1"
  [ -n "$kept_label" ] && [ "$value_of_kept_label" = "$kept_label_value" ]
}

leftovers_listed_by() {
  local listing id project value_of_kept_label
  listing=$(docker "$@" --filter "label=$leftovers_label" --format "$(format_with_project_and_kept_label)")
  while IFS='|' read -r id project value_of_kept_label; do
    if [ -n "$id" ] && ! is_kept "$value_of_kept_label"; then
      echo "$id|$project"
    fi
  done << LISTING
$listing
LISTING
}

wait_for_running_leftovers_outside_compose_projects() {
  local running id project
  running=$(leftovers_listed_by container ls)
  while IFS='|' read -r id project; do
    if [ -n "$id" ] && [ -z "$project" ]; then
      docker wait "$id" > /dev/null 2>&1 || true
    fi
  done << RUNNING
$running
RUNNING
}

remove_leftover_compose_projects() {
  local containers networks id project removed=" "
  containers=$(leftovers_listed_by container ls --all)
  networks=$(leftovers_listed_by network ls)
  while IFS='|' read -r id project; do
    if [ -z "$project" ]; then
      continue
    fi
    case $removed in
      *" $project "*) ;;
      *)
        sh "$sandbox_block_folder/remove-sandbox.sh" "$project"
        echo "$project"
        removed="$removed$project "
        ;;
    esac
  done << LEFTOVERS
$containers
$networks
LEFTOVERS
}

is_gone_or_being_removed() {
  local id="$1" status
  ! status=$(docker container inspect --format '{{ .State.Status }}' "$id" 2> /dev/null) || [ "$status" = removing ]
}

remove_leftover_containers_outside_compose_projects() {
  local leftovers id project
  leftovers=$(leftovers_listed_by container ls --all)
  while IFS='|' read -r id project; do
    if [ -n "$id" ] && [ -z "$project" ]; then
      docker rm --force --volumes "$id" > /dev/null || is_gone_or_being_removed "$id"
    fi
  done << LEFTOVERS
$leftovers
LEFTOVERS
}

wait_for_running_leftovers_outside_compose_projects
remove_leftover_compose_projects
remove_leftover_containers_outside_compose_projects
