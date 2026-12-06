#!/bin/sh
set -eu

: "${INNER_DOCKER_SERVICES_MODE:?}"
started_marker=/run/started
image_preparation_failed_marker=/run/image-preparation-failed
problems_since_file=/run/problems-since
checked_since_start_marker=/run/checked-since-start
seconds_before_a_problem_counts=90
seconds_a_restart_stays_a_problem=60
seconds_a_gap_keeps_a_problem=60
compose_command="docker compose --project-directory /inner-docker-services"

log() {
  echo "check-health: $1"
}

has_not_started_yet() {
  [ "$INNER_DOCKER_SERVICES_MODE" = keep-running ] && [ ! -f "$started_marker" ]
}

seconds_since() {
  local docker_time=$1
  docker_time=${docker_time%.*}
  echo $(($(date +%s) - $(date -u -d "$(echo "${docker_time%Z}" | tr T ' ')" +%s)))
}

list_problem_of_inner_service() {
  local name=$1 status=$2 exit_code=$3 health=$4 restart_count=$5 started_at=$6
  case $status in
    running)
      if [ "$health" = unhealthy ]; then
        echo "$name at-once $name is unhealthy"
      elif [ "$restart_count" -gt 0 ] && [ "$(seconds_since "$started_at")" -lt "$seconds_a_restart_stays_a_problem" ]; then
        echo "$name when-lasting $name restarted after it stopped"
      fi
      ;;
    restarting) echo "$name when-lasting $name stopped with exit code $exit_code and restarts" ;;
    exited)
      if [ "$exit_code" != 0 ]; then
        echo "$name when-lasting $name stopped with exit code $exit_code"
      fi
      ;;
    *) echo "$name when-lasting $name is $status" ;;
  esac
}

list_problems_of_inner_services() {
  local container_ids
  if [ ! -f /inner-docker-services/compose.yaml ]; then
    return
  fi
  if ! container_ids=$(su rootless -c "$compose_command ps --all --quiet"); then
    echo "inner-services when-lasting could not list the inner services"
    return
  fi
  if [ -z "$container_ids" ]; then
    return
  fi
  su rootless -c "docker container inspect --format \
    '{{.Name}} {{.State.Status}} {{.State.ExitCode}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}} {{.RestartCount}} {{.State.StartedAt}}' \
    $(echo "$container_ids" | tr '\n' ' ')" |
    while read -r name status exit_code health restart_count started_at; do
      list_problem_of_inner_service "${name#/}" "$status" "$exit_code" "$health" "$restart_count" "$started_at"
    done
}

list_problems() {
  if [ -f "$image_preparation_failed_marker" ]; then
    echo "image-preparation when-lasting could not prepare the images of the inner services at start"
  fi
  list_problems_of_inner_services
}

report_problems_that_count() {
  local problems=$1
  : > "$problems_since_file.new"
  printf '%s\n' "$problems" | awk \
    -v now="$(date +%s)" \
    -v record_file="$problems_since_file" \
    -v new_record_file="$problems_since_file.new" \
    -v seconds_before_a_problem_counts="$seconds_before_a_problem_counts" \
    -v seconds_a_gap_keeps_a_problem="$seconds_a_gap_keeps_a_problem" '
    BEGIN {
      while ((getline line < record_file) > 0) {
        split(line, field, " ")
        since[field[1]] = field[2]
        last_seen[field[1]] = field[3]
      }
    }
    NF > 0 {
      key = $1
      counts = $2
      message = $0
      sub(/^[^ ]+ [^ ]+ /, "", message)
      if (!(key in since)) {
        since[key] = now
      }
      last_seen[key] = now
      if (counts == "at-once" || now - since[key] >= seconds_before_a_problem_counts) {
        print "check-health: " message
        counted = 1
      }
    }
    END {
      for (key in since) {
        if (now - last_seen[key] < seconds_a_gap_keeps_a_problem) {
          print key, since[key], last_seen[key] > new_record_file
        }
      }
      exit counted
    }' || counted=yes
  mv "$problems_since_file.new" "$problems_since_file"
  [ "${counted:-no}" = no ]
}

is_first_check_since_start() {
  [ ! -f "$checked_since_start_marker" ]
}

if has_not_started_yet; then
  log "the sandbox has not started its inner services yet"
  exit 1
fi
problems=$(list_problems)
if is_first_check_since_start; then
  report_problems_that_count "$problems" || true
  touch "$checked_since_start_marker"
  exit 0
fi
if ! report_problems_that_count "$problems"; then
  exit 1
fi
