#!/usr/bin/env bash
# Fed to bash on anchor after the wipe variables.
set -uo pipefail
umask 077
: "${deployment_dir:?}" "${wipe_env:?}"

project_filter='label=com.docker.compose.project=forge-tools-prod'

remove_containers() {
  local output
  local -a containers
  output=$(docker ps -aq --filter "$project_filter") || return 31
  if [[ -z $output ]]; then
    return 0
  fi
  mapfile -t containers <<< "$output"
  docker stop -- "${containers[@]}" >/dev/null || return 31
  docker rm -v -f -- "${containers[@]}" >/dev/null || return 31
}

remove_volumes() {
  local output
  local -a volumes
  output=$(docker volume ls -q --filter "$project_filter") || return 32
  if [[ -z $output ]]; then
    return 0
  fi
  mapfile -t volumes <<< "$output"
  docker volume rm -- "${volumes[@]}" >/dev/null || return 32
}

remove_networks() {
  local output
  local -a networks
  output=$(docker network ls -q --filter "$project_filter") || return 33
  if [[ -z $output ]]; then
    return 0
  fi
  mapfile -t networks <<< "$output"
  docker network rm -- "${networks[@]}" >/dev/null || return 33
}

remove_env_file() {
  local env_file
  if [[ $wipe_env != true ]]; then
    return 0
  fi
  if [[ $deployment_dir != /* ]]; then
    deployment_dir=./$deployment_dir
  fi
  env_file="$deployment_dir/.env"
  if [[ -e $env_file || -L $env_file ]]; then
    rm -f -- "$env_file" || return 34
  fi
}

main() {
  [[ $wipe_env == true || $wipe_env == false ]] || exit 35
  # Share the deployment lock so a wipe cannot race with a rollout.
  exec 9>"$HOME/.forge-tools-prod.lock" && flock -w 600 9 || exit 10
  remove_containers || exit "$?"
  remove_volumes || exit "$?"
  remove_networks || exit "$?"
  remove_env_file || exit "$?"
}

main </dev/null; exit
