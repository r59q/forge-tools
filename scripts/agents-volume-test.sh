#!/usr/bin/env bash
# Exercises the production setup and chat routes with disposable volumes and credentials.
set -Eeuo pipefail

if (( $# != 7 )); then
  echo "usage: agents-volume-test.sh AGENTS CHAT SINTERGUILD CHECKOUTS BROKER PROXY MANAGEMENT" >&2
  exit 2
fi
export AGENTS_VOLUME_TEST_IMAGE=$1
export AGENTS_VOLUME_TEST_CHAT_IMAGE=${2:?set a local Forge Chat image}
export AGENTS_VOLUME_TEST_APP_IMAGE=${3:?set a local SinterGuild image}
export AGENTS_VOLUME_TEST_CHECKOUTS_IMAGE=$4 AGENTS_VOLUME_TEST_BROKER_IMAGE=$5
export AGENTS_VOLUME_TEST_PROXY_IMAGE=$6 AGENTS_VOLUME_TEST_MANAGEMENT_IMAGE=$7
docker image inspect "$@" nginx:1.28-alpine >/dev/null
repo=$(cd "$(dirname "$0")/.." && pwd)
base="$repo/deploy/prod/compose.yaml"
fixtures="$repo/scripts/testdata/agents-deployment"
work=$(mktemp -d)
export AGENTS_VOLUME_TEST_DIR="$work" AGENTS_VOLUME_TEST_FIXTURES="$fixtures"
project="agents-volume-test-${work##*.}"
project=${project,,}
export AGENTS_VOLUME_TEST_PROJECT="$project"
image_container=
host=sinter.test.invalid
operator=volume-test-operator
chat=volume-test-chat
alice=volume-test-subscriber-alice
bob=volume-test-subscriber-bob
clients=/api/setup/v1/clients
login=$clients/codex/sign-in
agents=/api/chat/v1/agents
saved_key='{"key":"codex-synthetic-saved"}'

compose() {
  timeout 60s docker compose --project-name "$project" --env-file "$work/env" \
    -f "$base" -f "$fixtures/compose.yaml" "$@"
}

cleanup() {
  local status=$?
  if (( status != 0 )); then
    compose ps -a >&2 || true
  fi
  compose down --volumes || true
  if [[ -n $image_container ]]; then
    docker rm -v "$image_container" >/dev/null || true
  fi
  rm -rf -- "$work"
}
trap cleanup EXIT
trap 'printf "Agents deployment check failed at line %s\n" "$LINENO" >&2' ERR

digest() { printf '%s' "$1" | sha256sum | cut -d' ' -f1; }

prepare_fixtures() {
  # Isolate the production model from the caller's deployment environment.
  local name
  while IFS= read -r name; do
    unset "$name"
    printf '%s=volume-test-placeholder-%s\n' "$name" "$name"
  done < <(grep -oE '\$\{[A-Z_]+:[?]' "$base" | sed -E 's/^..(.*):.$/\1/' | sort -u) > "$work/env"
  export SINTER_HOSTNAME_PRIMARY="$host" FORGE_MANAGEMENT_TOKEN="$operator" FORGE_CHAT_TOKEN="$chat"
  export FORGE_USERS_TOKEN=volume-test-users-service
  export FORGE_MANAGEMENT_GATEWAY_TOKEN=volume-test-management-gateway
  export FORGE_CHAT_GATEWAY_TOKEN=volume-test-chat-gateway
  export FORGE_AGENTS_TOKEN=volume-test-agents FORGE_AGENTS_DELEGATION_TOKEN=volume-test-delegation
  export FORGE_BROKER_KEY FORGE_BROKER_ADMIN_TOKEN=volume-test-broker-admin
  FORGE_BROKER_KEY=$(openssl rand -base64 32)
  export FORGE_PROXY_TOKEN=volume-test-connector-proxy-credential
  export FORGE_MANAGEMENT_MACHINE_CHECKOUT_PROXY_URL="https://$host"
  export AGENTS_VOLUME_TEST_DEPLOYMENT_KEY=
  printf 'FORGE_CHAT_SUBSCRIBERS_JSON={"alice":"%s","bob":"%s"}\n' \
    "$(digest "$alice")" "$(digest "$bob")" >> "$work/env"
  # Use only the synthetic registry, even when invoked from an operator shell.
  unset FORGE_CHAT_SUBSCRIBERS_JSON FORGE_AGENTS_CLIENTS FORGE_AGENTS_CODEX_DEVICE_AUTH FORGE_AGENTS_CLAUDE_ASSISTED_LOGIN

  mkdir -m 755 "$work/cli" "$work/tls"
  install -m 755 "$repo/forge-agents/service/cmd/forge-agents-service/testdata/codex-credential.sh" "$work/cli/"
  install -m 755 "$fixtures/paired-codex.cjs" "$work/paired-codex.cjs"
  install -m 644 "$fixtures/git.cjs" "$work/git.cjs"
  install -m 644 "$fixtures/models.cjs" "$work/tls/"
  openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=agents-volume-test' \
    -addext "subjectAltName=DNS:$host,DNS:api.openai.com" \
    -keyout "$work/tls/key.pem" -out "$work/tls/cert.pem" > "$work/openssl.log" 2>&1
  chmod 644 "$work/tls/key.pem" "$work/tls/cert.pem"
}

# Public requests always traverse nginx, SinterGuild, Chat and Agents.
request() {
  local method=$1 path=$2 want=$3 token=$4 proof=${5:-} body=${6:-} status
  local headers=(-H "Authorization: Bearer $token" -H "Origin: ${TEST_ORIGIN:-$url}")
  if [[ -n $proof ]]; then
    headers+=(-H "X-Forge-Subscriber-Token: $proof")
  fi
  if [[ -n $body ]]; then
    headers+=(-H 'Content-Type: application/json' --data-binary "$body")
  fi
  status=$(curl --disable -sS --noproxy '*' --max-time 5 --cacert "$work/tls/cert.pem" \
    --resolve "$host:$port:127.0.0.1" -X "$method" "${headers[@]}" \
    -o "$work/body" -w '%{http_code}' "$url$path") || return
  if [[ $status != "$want" ]]; then
    printf '%s %s returned HTTP %s, expected %s\n' "$method" "$path" "$status" "$want" >&2
    return 1
  fi
  assert_redacted "$work/body" || return
  if [[ $proof == "$alice" && ( $path == "$login/start" || $path == "$login" ) ]] &&
    assert_json '.phase == "pending"'; then
    return
  fi
  assert_no_device_code "$work/body"
}

assert_redacted() {
  if grep -Eq 'codex-synthetic-saved|client-credential|synthetic-native-|synthetic-private-diagnostic|volume-test-(operator|chat|agents|delegation|users-service|management-gateway|chat-gateway|subscriber-|worker-local)' "$1"; then
    echo "Credential or private diagnostic appeared in a public response or log" >&2
    return 1
  fi
}

assert_no_device_code() {
  if grep -Fq 'ABCD-EFGH' "$1"; then
    echo "Device code appeared outside the subscriber's pending sign-in" >&2
    return 1
  fi
}

assert_json() {
  jq -e "$1" "$work/body" >/dev/null
}

enable_default_machine() {
  local attempt
  for ((attempt = 0; attempt < 30; attempt++)); do
    if request PUT /api/setup/v1/machines/default 200 "$operator" "" '{"name":"Built-in server"}' 2>/dev/null; then
      return
    fi
    sleep 1
  done
  request PUT /api/setup/v1/machines/default 200 "$operator" "" '{"name":"Built-in server"}'
}

wait_for_setup() {
  local attempt
  for ((attempt = 0; attempt < 30; attempt++)); do
    if request GET "$clients" 200 "$operator" 2>/dev/null; then
      return
    fi
    sleep 1
  done
  request GET "$clients" 200 "$operator"
}

assert_account_scope() {
  request GET "$clients?source=account" 200 "$chat" "$alice"
  assert_json 'any(.clients[]; .client == "codex" and .source == "account" and .state == "ready")'
  request GET "$clients?source=account" 200 "$chat" "$bob"
  assert_json 'any(.clients[]; .client == "codex" and .source == "account" and .state == "needs_setup")'
  request GET "$agents/$account_agent" 403 "$chat"
  request GET "$agents/$account_agent" 403 "$chat" "$bob"
  request POST "$agents/$account_agent/messages" 403 "$chat" "$bob" '{"text":"Forbidden turn"}'
}

turn() {
  local agent=$1 method=$2 number=$3 proof=${4:-} attempt
  request POST "$agents/$agent/messages" 200 "$chat" "$proof" '{"text":"Synthetic Codex turn"}'
  for ((attempt = 0; attempt < 30; attempt++)); do
    request GET "$agents/$agent/events" 200 "$chat" "$proof"
    if jq -e --argjson turn "$number" 'any(.events[]?; .turn == $turn and .kind == "result")' "$work/body" >/dev/null; then
      jq -e --argjson turn "$number" --arg method "$method" \
        'any(.events[]; .turn == $turn and .kind == "result" and .status == "success")
          and any(.events[]; .turn == $turn and .role == "assistant" and (.text | startswith($method + " ")))' \
        "$work/body" >/dev/null
      return
    fi
    sleep 1
  done
  printf 'Timed out waiting for the %s turn\n' "$method" >&2
  return 1
}

assert_private_volume() {
  compose exec -T agents sh -ec '
    volume=/agents-data
    test "$(id -u):$(id -g)" = 65532:65532
    test "$(stat -c "%a %u:%g" "$volume")" = "700 65532:65532"
    probe=$(mktemp "$volume/.write-test.XXXXXX")
    rm "$probe"
    test ! -e /home/agent/.codex/auth.json
    if [ "$#" -gt 0 ]; then
      client="$volume/credentials/$1"
      profile="$client/account-$2"
      for dir in "$volume/credentials" "$client" "$profile"; do
        test "$(stat -c "%a %u:%g" "$dir")" = "700 65532:65532"
      done
      for file in "$client/key.json" "$profile/auth.json"; do
        test "$(stat -c "%a %u:%g" "$file")" = "600 65532:65532"
      done
    fi
  ' sh "$@"
}

edit_volume_root() {
  compose run --rm --no-deps -T --user 0:0 --entrypoint /bin/sh agents -ec "$1"
}

prepare_fixtures
# docker export shows the image directory underneath the declared VOLUME.
image_container=$(docker create "$AGENTS_VOLUME_TEST_IMAGE")
metadata=$(docker export "$image_container" | tar --numeric-owner -tvf - agents-data)
[[ $metadata == "drwx------ 65532/65532 "* ]]

compose up -d --no-deps agents chat sinterguild models broker proxy management git
compose up -d --no-deps nginx
port=$(compose port nginx 443)
port=${port##*:}
url="https://$host:$port"
enable_default_machine
wait_for_setup
assert_json 'any(.clients[]; .client == "codex" and .state == "needs_setup" and .canSignIn and .canSaveKey)
  and any(.clients[]; .client == "agy" and .state == "needs_setup" and .canSaveKey and (.canSignIn | not))
  and any(.clients[]; .client == "claude" and .canSaveKey and (.canSignIn | not))
  and any(.clients[]; .client == "gemini" and .canSaveKey and (.canSignIn | not))'
assert_private_volume

request PUT "$clients/codex/key" 401 "$chat" "$alice" "$saved_key"
TEST_ORIGIN=https://other.test.invalid request PUT "$clients/codex/key" 403 "$operator" "" "$saved_key"
request POST "$clients/codex/key/verify" 200 "$operator" "" "$saved_key"
request GET "$clients" 200 "$operator"
assert_json 'any(.clients[]; .client == "codex" and .state == "needs_setup")'
request PUT "$clients/codex/key" 200 "$operator" "" "$saved_key"
request DELETE "$clients/codex/key" 401 "$chat"
request POST "$agents" 200 "$chat" "" '{"client":"codex"}'
assert_json '.credentialSource == "saved"'
saved_agent=$(jq -er .id "$work/body")
turn "$saved_agent" saved 1

request POST "$login/start" 403 "$operator"
request POST "$login/start" 200 "$operator" "$alice"
assert_json '.phase == "pending" and (.instruction | contains("ABCD-EFGH"))'
request GET "$login" 200 "$operator" "$bob"
assert_json '.phase == "denied" and (has("instruction") | not)'
(umask 022; printf 'complete\n' > "$work/cli/codex-credential.sh.device")
for ((attempt = 0; attempt < 30; attempt++)); do
  request GET "$login" 200 "$operator" "$alice"
  if assert_json '.phase == "completed"'; then
    break
  fi
  sleep 1
done
assert_json '.phase == "completed" and (has("instruction") | not)'
request POST "$agents" 200 "$chat" "$alice" '{"client":"codex","credentialSource":"account"}'
assert_json '.credentialSource == "account"'
account_agent=$(jq -er .id "$work/body")
turn "$account_agent" account 1 "$alice"
assert_account_scope
assert_private_volume "$(digest codex)" "$(digest alice)"

# A populated volume is not initialized again from the image. Keep the existing
# data and verify the service refuses a legacy root with overly broad permissions.
original=$(compose ps -q agents)
compose stop agents
edit_volume_root 'chmod 0755 /agents-data && chown 0:0 /agents-data'
status=0
output=$(compose run --rm --no-deps -T agents 2>&1) || status=$?
[[ $status == 1 && $output == *"data directory must not be accessible to group or others (mode -rwxr-xr-x)"* ]]
edit_volume_root 'chmod 0700 /agents-data && chown 65532:65532 /agents-data'

# Supply a competing deployment key after recreation. Existing agents must
# keep their method and the default must still resolve to the saved key.
export AGENTS_VOLUME_TEST_DEPLOYMENT_KEY=client-credential
compose up -d --no-deps --force-recreate agents
[[ $(compose ps -q agents) != "$original" ]]
wait_for_setup
assert_json 'any(.clients[]; .client == "codex" and .source == "saved" and .state == "ready" and .deploymentKey)'
assert_private_volume "$(digest codex)" "$(digest alice)"
assert_account_scope
turn "$saved_agent" saved 2
turn "$account_agent" account 2 "$alice"
request DELETE "$clients/codex/key" 200 "$operator"
request GET "$clients" 200 "$chat"
assert_json 'any(.clients[]; .client == "codex" and .source == "saved" and .state == "needs_setup" and .deploymentKey)'
request PUT "$clients/codex/source" 200 "$operator" "" '{"source":"environment"}'
request GET "$clients" 200 "$chat"
assert_json 'any(.clients[]; .client == "codex" and .source == "environment" and .state == "ready")'
request POST "$agents" 200 "$chat" "" '{"client":"codex","credentialSource":"environment"}'
assert_json '.credentialSource == "environment"'
turn "$(jq -er .id "$work/body")" environment 1

compose logs --no-color agents chat sinterguild nginx models broker proxy management git > "$work/logs"
assert_redacted "$work/logs"
assert_no_device_code "$work/logs"
echo "ok: public setup, credential selection, subscriber scope and recreated Agents volume"

AGENTS_VOLUME_TEST_PORT=$port AGENTS_VOLUME_TEST_SUBSCRIBER=$alice \
  node "$fixtures/paired-machines.mjs" "$account_agent"
