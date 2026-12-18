#!/usr/bin/env bash
# Fed to bash on anchor after the deployment variables and Compose YAML.
set -uo pipefail
umask 077
: "${deployment_dir:?}" "${compose_yaml:?}" "${sinter_hostname_primary:?}" "${sinter_hostname_reactor:?}"

compose() {
  docker compose --project-name forge-tools-prod --env-file .env -f compose.yaml "$@"
}

prepare_directory() {
  if [[ $deployment_dir != /* ]]; then
    deployment_dir=./$deployment_dir
  fi
  mkdir -p -- "$deployment_dir" &&
    cd -- "$deployment_dir" &&
    mkdir -p -m 755 explorer-content &&
    printf '%s' "$compose_yaml" > compose.yaml.new &&
    mv -- compose.yaml.new compose.yaml
}

secret_probe() {
  # Let Compose read its .env syntax, including quoted and multiline values.
  printf 'services:\n  secrets:\n    image: scratch\n    environment:\n'
  local name
  for name in FORGE_BROKER_KEY FORGE_BROKER_ADMIN_TOKEN FORGE_PROXY_TOKEN FORGE_MANAGEMENT_TOKEN \
    FORGE_REPOSITORIES_TOKEN FORGE_REPOSITORIES_CONNECTOR_TOKEN \
    FORGE_ISSUES_TOKEN FORGE_ISSUES_CONNECTOR_TOKEN \
    FORGE_ACTIONS_TOKEN FORGE_ACTIONS_CONNECTOR_TOKEN \
    FORGE_CHECKOUTS_TOKEN FORGE_CHECKOUTS_CONNECTOR_TOKEN \
    FORGE_CODE_TOKEN FORGE_CODE_CONNECTOR_TOKEN \
    FORGE_CHANGES_TOKEN FORGE_CHANGES_CONNECTOR_TOKEN \
    FORGE_REVIEW_TOKEN FORGE_REVIEW_CONNECTOR_TOKEN \
    FORGE_PIPEPRINT_TOKEN FORGE_EXPLORER_TOKEN FORGE_SYMBOLS_TOKEN FORGE_SEARCH_TOKEN \
    FORGE_AGENTS_TOKEN FORGE_CHAT_TOKEN FORGE_AGENTS_DELEGATION_TOKEN FORGE_CHAT_SUBSCRIBERS_JSON \
    FORGE_USERS_TOKEN FORGE_MANAGEMENT_GATEWAY_TOKEN FORGE_CHAT_GATEWAY_TOKEN \
    FORGE_REACTOR_TOKEN FORGE_REACTOR_CONNECTOR_TOKEN FORGE_REACTOR_RABBITMQ_PASSWORD; do
    printf "      %s: \"\${%s+set}\"\n" "$name" "$name"
  done
}

initialize_env() (
  local probe missing name value entries='' env_path staged
  [[ -e .env ]] || touch .env || return 21
  [[ -f .env ]] && chmod 600 .env || return 21
  probe=$(secret_probe |
    docker compose --project-name forge-tools-prod --env-file .env -f - config --format json) || return 22
  missing=$(jq -er '.services.secrets.environment | to_entries | map(select(.value == "").key) | join("\n")' \
    <<< "$probe") || return 23
  if [[ -z $missing ]]; then
    return
  fi
  while IFS= read -r name; do
    if [[ $name == FORGE_BROKER_KEY ]]; then
      value=$(openssl rand -base64 32) || return 24
    elif [[ $name == FORGE_CHAT_SUBSCRIBERS_JSON ]]; then
      value='{}'
    else
      value=$(openssl rand -hex 32) || return 24
    fi
    entries+="$name=$value"$'\n'
  done <<< "$missing"
  env_path=$(realpath -- .env) || return 25
  staged=$(mktemp -- "$env_path.XXXXXXXX") || return 25
  trap 'rm -f -- "$staged"' EXIT
  { cat "$env_path" && printf '\n%s' "$entries"; } > "$staged" &&
    mv -- "$staged" "$env_path" || return 25
)

http_get() {
  local timeout=$1
  shift
  curl --disable --silent --show-error --noproxy '*' --max-time "$timeout" "$@"
}

home_page() {
  local response
  response=$(http_get 5 --header "Host: $sinter_hostname_primary" --write-out '\n%{http_code}' \
    http://127.0.0.1:7385/) || return 1
  [[ ${response##*$'\n'} == 200 && $response == *'<title>SinterGuild</title>'* ]]
}

auth_status() {
  local response body status
  response=$(http_get 5 --header "Host: $sinter_hostname_primary" --write-out '\n%{http_code}' \
    http://127.0.0.1:7385/api/auth/status) || return 1
  status=${response##*$'\n'}
  body=${response%$'\n'*}
  [[ $status == 200 ]] &&
    jq -e '(.authenticated | type) == "boolean" and (.bootstrapRequired | type) == "boolean" and (.providers | type) == "array"' \
      <<< "$body" >/dev/null
}

gateway_status() {
  local status
  # Pass the bearer header on stdin to keep it out of curl's arguments.
  status=$(printf 'Authorization: Bearer %s\n' "$2" |
    http_get "${3:-5}" --header @- --header "Host: $sinter_hostname_primary" \
      --output /dev/null --write-out '%{http_code}' "http://127.0.0.1:7385$1") || return 1
  [[ $status == 200 ]]
}

reactor_status() {
  local status
  status=$(http_get 5 --header "Host: $sinter_hostname_reactor" \
    --output /dev/null --write-out '%{http_code}' http://127.0.0.1:7395/v1/subscriptions) || return 1
  [[ $status == 401 ]]
}

probe_routes() {
  home_page || return 16
  auth_status || return 27
  gateway_status /api/management/v1/connections "$1" || return 17
  gateway_status /api/chat/v1/chat-metadata "$2" || return 18
  # Agents can spend ten seconds checking provider readiness before replying.
  gateway_status /api/setup/v1/clients "$1" 15 || return 26
  reactor_status || return 19
}

smoke_check() {
  local model management chat status deadline
  model=$(compose config --format json) &&
    management=$(jq -er '.services.management.environment.FORGE_MANAGEMENT_TOKEN' <<< "$model") &&
    chat=$(jq -er '.services.chat.environment.FORGE_CHAT_TOKEN' <<< "$model") || return 15
  deadline=$((SECONDS + 90))
  until probe_routes "$management" "$chat"; do
    status=$?
    (( SECONDS < deadline )) || return "$status"
    sleep 2
  done
}

main() {
  command -v jq >/dev/null || exit 20
  # Keep the host locked if the runner loses its SSH connection during a rollout.
  exec 9>"$HOME/.forge-tools-prod.lock" && flock -w 600 9 || exit 10
  export SINTER_HOSTNAME_PRIMARY=$sinter_hostname_primary SINTER_HOSTNAME_REACTOR=$sinter_hostname_reactor
  prepare_directory || exit 11
  initialize_env || exit "$?"
  compose pull --quiet || exit 13
  compose up -d --wait --wait-timeout 300 || exit 14
  smoke_check
}

main </dev/null; exit
