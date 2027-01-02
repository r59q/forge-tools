#!/bin/sh
# Tests the running full-stack example against a real forge repository.
#
# Usage: FORGE_TEST_TOKEN=<token> scripts/integration-test.sh
#   FORGE_TEST_TOKEN       forge token with read access to the repository
#   FORGE_TEST_FORGE       github (default), gitlab or forgejo
#   FORGE_TEST_HOST        forge host, such as git.example.com; defaults to
#                          github.com, gitlab.com or codeberg.org
#   FORGE_TEST_REPOSITORY  repository to read, default r59q/test-repo
#
# Start the stack first with scripts/fullstack.sh start. The test adds its
# own connection and removes it again. Needs curl and jq.
set -eu
: "${FORGE_TEST_TOKEN:?set FORGE_TEST_TOKEN}"
forge=${FORGE_TEST_FORGE:-github}
host=${FORGE_TEST_HOST:-}
repo=${FORGE_TEST_REPOSITORY:-r59q/test-repo}
url=http://127.0.0.1:8083
token=$(sed -n 's/^FORGE_MANAGEMENT_TOKEN=//p' "$(dirname "$0")/../examples/fullstack/.env")

checkout_token=$(sed -n 's/^FORGE_CHECKOUTS_TOKEN=//p' "$(dirname "$0")/../examples/fullstack/.env")
checkout_url=http://127.0.0.1:8088
checkout_ids=""
checkout_api() { curl -fsS -H "Authorization: Bearer $checkout_token" "$@"; }
api() { curl -fsS -H "Authorization: Bearer $token" "$@"; }
fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# Management has no health route; wait until it answers.
i=0
until api -o /dev/null "$url/v1/connections" 2>/dev/null; do
  i=$((i + 1))
  [ "$i" -lt 60 ] || fail "management did not start"
  sleep 2
done

# Explorer uses its own configured sample root, independent of forge/checkout state.
FORGE_EXPLORER_TEST_TOKEN=$(sed -n 's/^FORGE_EXPLORER_TOKEN=//p' "$(dirname "$0")/../examples/fullstack/.env") \
  sh "$(dirname "$0")/explorer-integration-test.sh"

# Pipeprint compiles request content only, independent of forge state.
FORGE_PIPEPRINT_TEST_TOKEN=$(sed -n 's/^FORGE_PIPEPRINT_TOKEN=//p' "$(dirname "$0")/../examples/fullstack/.env") \
  sh "$(dirname "$0")/pipeprint-integration-test.sh"

# Symbols analyzes request content only, independent of forge state.
FORGE_SYMBOLS_TEST_TOKEN=$(sed -n 's/^FORGE_SYMBOLS_TOKEN=//p' "$(dirname "$0")/../examples/fullstack/.env") \
  sh "$(dirname "$0")/symbols-integration-test.sh"

# Agents and chat can create sessions without running a model.
env_file="$(dirname "$0")/../examples/fullstack/.env"
agents_token=$(sed -n 's/^FORGE_AGENTS_TOKEN=//p' "$env_file")
FORGE_AGENTS_TEST_TOKEN=$agents_token \
  sh "$(dirname "$0")/agents-integration-test.sh"
chat_token=$(sed -n 's/^FORGE_CHAT_TOKEN=//p' "$env_file")
FORGE_CHAT_TEST_TOKEN=$chat_token \
  FORGE_CHAT_TEST_OPERATOR_TOKEN=$token \
  FORGE_CHAT_TEST_AGENTS_TOKEN=$agents_token \
  sh "$(dirname "$0")/chat-integration-test.sh"

# SinterGuild serves both APIs on one origin with the respective bearer token.
sinterguild_url=http://127.0.0.1:8098
users_url=http://127.0.0.1:8100
users_token=$(sed -n 's/^FORGE_USERS_TOKEN=//p' "$env_file")
curl -fsS "$sinterguild_url/" | grep -q '<title>SinterGuild</title>' || fail "SinterGuild shell"

# Verify forge-users authentication and SinterGuild auth status/boundaries without creating users.
[ "$(curl -sS -o /dev/null -w '%{http_code}' "$users_url/v1/auth/status")" = 401 ] ||
  fail "forge-users accepted unauthenticated /v1/auth/status"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer invalid-token' "$users_url/v1/auth/status")" = 401 ] ||
  fail "forge-users accepted invalid token on /v1/auth/status"
curl -fsS -H "Authorization: Bearer $users_token" "$users_url/v1/auth/status" |
  jq -e '((.bootstrapRequired // false) | type) == "boolean" and ((.providers // []) | type) == "array"' >/dev/null ||
  fail "forge-users /v1/auth/status"
curl -fsS "$sinterguild_url/api/auth/status" |
  jq -e '.authenticated == false and (.bootstrapRequired | type) == "boolean" and (.providers | type) == "array"' >/dev/null ||
  fail "SinterGuild /api/auth/status"
[ "$(curl -sS -o /dev/null -w '%{http_code}' "$sinterguild_url/api/auth/me/identities")" = 401 ] ||
  fail "SinterGuild accepted unauthenticated /api/auth/me/identities"
[ "$(curl -sS -o /dev/null -w '%{http_code}' "$sinterguild_url/api/auth/admin/users")" = 401 ] ||
  fail "SinterGuild accepted unauthenticated /api/auth/admin/users"
[ "$(curl -sS -o /dev/null -w '%{http_code}' "$sinterguild_url/api/management/v1/connections")" = 401 ] ||
  fail "SinterGuild accepted unauthenticated management request"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H 'X-Forge-User-Id: forged' -H 'X-Forge-User-Role: admin' \
  "$sinterguild_url/api/management/v1/connections")" = 401 ] ||
  fail "SinterGuild accepted forged identity headers without gateway auth"
[ "$(curl -sS -o /dev/null -w '%{http_code}' "$sinterguild_url/api/chat/v1/chat-metadata")" = 401 ] ||
  fail "SinterGuild accepted unauthenticated chat request"
echo "ok: forge-users authentication and SinterGuild auth boundaries"

chat_metadata="$sinterguild_url/api/chat/v1/chat-metadata"
curl -fsS -H "Authorization: Bearer $chat_token" "$chat_metadata" >/dev/null || fail "SinterGuild chat access"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $token" "$chat_metadata")" = 401 ] ||
  fail "SinterGuild accepted a management token for chat"

# Check setup through SinterGuild without touching any configured provider key.
setup_clients="$sinterguild_url/api/setup/v1/clients"
direct_clients=$(curl -fsS -H "Authorization: Bearer $agents_token" "http://127.0.0.1:8096/v1/clients") ||
  fail "Agents client listing"
proxied_clients=$(api "$setup_clients") || fail "SinterGuild operator setup listing"
printf '%s\n' "$proxied_clients" |
  jq -e 'any(.clients[]; .client == "agy"
      and (.source == "environment" or .source == "saved")
      and (.state == "ready" or .state == "needs_setup" or .state == "needs_attention")
      and (.deploymentKey | type == "boolean")
      and .canSaveKey and (.canSignIn | type == "boolean"))
    and any(.clients[]; .client == "codex" and .canSaveKey)
    and any(.clients[]; .client == "claude" and .canSaveKey)
    and any(.clients[]; .client == "gemini" and .canSaveKey and (.canSignIn | not))' >/dev/null ||
  fail "SinterGuild operator setup"
jq -ne --argjson direct "$direct_clients" --argjson proxied "$proxied_clients" \
  '($direct.clients | sort_by(.client)) == ($proxied.clients | sort_by(.client))' >/dev/null ||
  fail "SinterGuild client listing diverged from Agents"
for client_name in agy claude codex gemini; do
  [ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $chat_token" \
    -H "Origin: $sinterguild_url" -X PUT -d '{}' "$setup_clients/$client_name/key")" = 401 ] ||
    fail "SinterGuild accepted a chat token for $client_name key setup"
  [ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $chat_token" \
    -H "Origin: $sinterguild_url" -X PUT -d '{"source":"environment"}' "$setup_clients/$client_name/source")" = 401 ] ||
    fail "SinterGuild accepted a chat token for $client_name source setup"
  [ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $chat_token" \
    -H "Origin: $sinterguild_url" -X POST "$setup_clients/$client_name/sign-in/start")" = 401 ] ||
    fail "SinterGuild accepted a chat token for $client_name sign-in setup"
done
echo "ok: SinterGuild operator setup and chat authorization"

# Exercise enrollment authorization without creating subscribers, issuing invites, or contacting a provider.
setup_subscribers="$sinterguild_url/api/setup/v1/subscribers"
setup_invites="$sinterguild_url/api/setup/v1/subscriber-invites"
chat_redeem="$sinterguild_url/api/chat/v1/subscriber-invites/redeem"
invalid_subscriber='{"subscriberId":"invalid/id"}'
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $chat_token" \
  -H "Origin: $sinterguild_url" -H 'Content-Type: application/json' -d "$invalid_subscriber" "$setup_subscribers")" = 401 ] ||
  fail "SinterGuild accepted chat authority for subscriber provisioning"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $token" \
  -H "Origin: $sinterguild_url" -H 'Content-Type: application/json' -d "$invalid_subscriber" "$setup_subscribers")" = 400 ] ||
  fail "SinterGuild operator subscriber provisioning validation"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $chat_token" \
  -H "Origin: $sinterguild_url" -H 'Content-Type: application/json' -d '{}' "$sinterguild_url/api/chat/v1/subscribers")" = 404 ] ||
  fail "SinterGuild exposed subscriber provisioning under chat prefix"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $chat_token" \
  -H "Origin: $sinterguild_url" -H 'Content-Type: application/json' -d "$invalid_subscriber" "$setup_invites")" = 401 ] ||
  fail "SinterGuild accepted chat authority for invite creation"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $token" \
  -H "Origin: $sinterguild_url" -H 'Content-Type: application/json' -d "$invalid_subscriber" "$setup_invites")" = 400 ] ||
  fail "SinterGuild operator invite validation"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $chat_token" \
  -H "Origin: $sinterguild_url" -H 'Content-Type: application/json' -d '{}' "$chat_redeem")" = 400 ] ||
  fail "SinterGuild chat redemption validation"
echo "ok: SinterGuild subscriber enrollment authorization"

# Read machine state through the gateway without creating persistent test identities.
machines="$sinterguild_url/api/setup/v1/machines"
api "$machines" | jq -e '(.machines | type) == "array"' >/dev/null || fail "SinterGuild machine listing"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $chat_token" \
  -H 'Content-Type: application/json' -d '{"name":"test"}' "$machines")" = 401 ] ||
  fail "SinterGuild accepted chat authority for machine enrollment"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$sinterguild_url/api/setup/v1/machine-enrollments/exchange")" = 404 ] ||
  fail "SinterGuild exposed worker exchange"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
  -d '{"enrollmentCode":"invalid-fixture"}' "$sinterguild_url/api/worker/v1/machine-enrollments/exchange")" = 401 ] ||
  fail "SinterGuild worker enrollment authentication"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  -H 'Sec-WebSocket-Protocol: forge-agents-h2-v1' \
  -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
  "$sinterguild_url/api/worker/v1/machines/00000000000000000000000000000000/connect")" = 401 ] ||
  fail "SinterGuild worker upgrade authentication"
echo "ok: SinterGuild machine management boundary"

# The reactor uses its configured webhook source and RabbitMQ, independent of forge state.
FORGE_REACTOR_TEST_TOKEN=$(sed -n 's/^FORGE_REACTOR_TOKEN=//p' "$env_file") \
  FORGE_REACTOR_TEST_WEBHOOK_SECRET=$(sed -n 's/^FORGE_REACTOR_WEBHOOK_SECRET=//p' "$env_file") \
  FORGE_REACTOR_TEST_RABBITMQ_PASSWORD=$(sed -n 's/^FORGE_REACTOR_RABBITMQ_PASSWORD=//p' "$env_file") \
  sh "$(dirname "$0")/reactor-integration-test.sh"

# The forge token goes through stdin to keep it out of process arguments.
conn=$(jq -n --arg f "$forge" --arg h "$host" --arg c "$FORGE_TEST_TOKEN" \
  '{forge: $f, host: $h, name: "integration-test-\($f)", credential: $c}' |
  api "$url/v1/connections" -d @-) || fail "add $forge connection"
id=$(echo "$conn" | jq -r .id)
machine_grant="$url/v1/machine-checkouts/integration-test-$id"
cleanup_checkouts() {
  # Includes failed attempts created while startup registration was pending.
  checkout_ids=$(checkout_api "$checkout_url/v1/checkouts" 2>/dev/null |
    jq -r --arg source "$id" '.checkouts[]? | select(.repository.source == $source) | .id') || true
  for checkout_id in $checkout_ids; do
    checkout_api -X DELETE "$checkout_url/v1/checkouts/$checkout_id" >/dev/null 2>&1 || true
  done
}
cleanup() {
  api -X DELETE "$machine_grant" >/dev/null 2>&1 || true
  cleanup_checkouts
  api -X DELETE "$url/v1/connections/$id" >/dev/null 2>&1 || true
}
trap cleanup EXIT
echo "$conn" | jq -e '.status == "ok"' >/dev/null || fail "new connection is not ok"
echo "ok: add connection"

# The checkout grant endpoint uses operator authority, independently of Chat.
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $chat_token" \
  -H 'Content-Type: application/json' -X PUT -d '{}' "$machine_grant")" = 401 ] ||
  fail "management accepted chat authority for a checkout grant"

machine_proxy=${FORGE_MANAGEMENT_MACHINE_CHECKOUT_PROXY_URL:-}
if [ -z "$machine_proxy" ]; then
  machine_proxy=$(sed -n 's/^FORGE_MANAGEMENT_MACHINE_CHECKOUT_PROXY_URL=//p' "$env_file")
fi
if [ -n "$machine_proxy" ]; then
  grant=$(jq -n --arg id "$id" '{connectionIds: [$id]}' |
    api -X PUT -H 'Content-Type: application/json' -d @- "$machine_grant") ||
    fail "provision machine checkout grant"
  grant_token=$(printf '%s' "$grant" | jq -er '.token | select(length > 0)') ||
    fail "missing machine checkout token"
  printf '%s' "$grant" | jq -e --arg origin "${machine_proxy%/}" '.proxyUrl == $origin' >/dev/null ||
    fail "unexpected machine checkout proxy"

  # Read the machine token from stdin so it stays out of URLs and arguments.
  grant_api() {
    printf 'Authorization: Bearer %s\n' "$grant_token" | curl -sS -H @- "$@"
  }
  grant_api "${machine_proxy%/}/connections" |
    jq -e --arg id "$id" '.connections | map(.id) == [$id]' >/dev/null ||
    fail "unexpected machine checkout scope"
  api -X DELETE "$machine_grant" >/dev/null || fail "withdraw machine checkout grant"
  [ "$(grant_api -o /dev/null -w '%{http_code}' "${machine_proxy%/}/connections")" = 401 ] ||
    fail "withdrawn machine grant still works"
fi
echo "ok: machine checkout access boundary"

# Managed webhook sources need a GitHub or Forgejo connection.
if [ "$forge" != gitlab ]; then
  FORGE_WEBHOOKS_TEST_TOKEN=$token FORGE_WEBHOOKS_TEST_CONNECTION=$id \
    FORGE_WEBHOOKS_TEST_FORGE=$forge FORGE_WEBHOOKS_TEST_REPOSITORY=$repo \
    sh "$(dirname "$0")/webhooks-integration-test.sh"
fi

api -X POST "$url/v1/connections/$id/test" -d '{}' | jq -e '.status == "ok"' >/dev/null ||
  fail "test connection"
echo "ok: test connection"

api "$url/v1/repositories" |
  jq -e --arg id "$id" --arg r "$repo" 'any(.repositories[]?; .sourceId == $id and .path == $r)' >/dev/null ||
  fail "$repo not in repositories"
echo "ok: list repositories"
api "$sinterguild_url/api/management/v1/repositories" |
  jq -e --arg id "$id" --arg r "$repo" 'any(.repositories[]?; .sourceId == $id and .path == $r)' >/dev/null ||
  fail "$repo not visible through SinterGuild"
echo "ok: SinterGuild shell and separate service access"

api "$url/v1/issues?state=all&source=$id&repository=$repo" |
  jq -e --arg r "$repo" '.configured and all(.issues[]?; .repository == $r)' >/dev/null ||
  fail "list issues of $repo"
echo "ok: list issues"

# Pipeline browsing uses the same source and repository as the other tools.
FORGE_ACTIONS_TEST_TOKEN=$(sed -n 's/^FORGE_ACTIONS_TOKEN=//p' "$env_file") \
  FORGE_ACTIONS_TEST_MANAGEMENT_TOKEN=$token FORGE_ACTIONS_TEST_SOURCE=$id \
  FORGE_ACTIONS_TEST_FORGE=$forge FORGE_ACTIONS_TEST_HOST=$host FORGE_ACTIONS_TEST_REPOSITORY=$repo \
  sh "$(dirname "$0")/actions-integration-test.sh"

# Environments checks authorization, native forge support and safe-mode default
# (or a live rental when FORGE_ENVIRONMENTS_TEST_VENDOR is explicitly set).
FORGE_ENVIRONMENTS_TEST_TOKEN=$(sed -n 's/^FORGE_ENVIRONMENTS_TOKEN=//p' "$env_file") \
  FORGE_ENVIRONMENTS_TEST_VENDOR=${FORGE_ENVIRONMENTS_TEST_VENDOR:-} \
  FORGE_ENVIRONMENTS_TEST_SOURCE=$id FORGE_ENVIRONMENTS_TEST_FORGE=$forge \
  FORGE_ENVIRONMENTS_TEST_REPOSITORY=$repo \
  sh "$(dirname "$0")/environments-integration-test.sh"

# Checkout creation uses the connector's authenticated Git route.
# Startup registration may still be finishing, so retry without leaving ready copies.
i=0
while :; do
  checkout=$(jq -n --arg source "$id" --arg repo "$repo" \
    '{repository:{source:$source,path:$repo},reference:"HEAD"}' |
    checkout_api "$checkout_url/v1/checkouts" -d @-) && break
  i=$((i + 1))
  [ "$i" -lt 30 ] || fail "create connected checkout"
  sleep 2
done
checkout_id=$(echo "$checkout" | jq -r .id)
checkout_ids="$checkout_id"
revision=$(echo "$checkout" | jq -r .revision)
echo "$checkout" | jq -e '.state == "ready" and (.revision | length > 0)' >/dev/null || fail "checkout not ready"
checkout_api "$checkout_url/v1/checkouts/$checkout_id/status" |
  jq -e --arg revision "$revision" '.revision == $revision and (.files | length == 0)' >/dev/null || fail "checkout status"
checkout_api "$checkout_url/v1/checkouts/$checkout_id/diff" |
  jq -e '(.staged // "") == "" and (.unstaged // "") == ""' >/dev/null || fail "checkout diff"
# Search reads the ready checkout; the cleanup trap removes it if this fails.
FORGE_SEARCH_TEST_TOKEN=$(sed -n 's/^FORGE_SEARCH_TOKEN=//p' "$env_file") \
  FORGE_SEARCH_TEST_CHECKOUT=$checkout_id FORGE_SEARCH_TEST_REVISION=$revision \
  FORGE_SEARCH_TEST_SOURCE=$id FORGE_SEARCH_TEST_REPOSITORY=$repo \
  FORGE_SEARCH_TEST_CHECKOUTS_TOKEN=$checkout_token FORGE_SEARCH_TEST_CHECKOUTS_URL=$checkout_url \
  sh "$(dirname "$0")/search-integration-test.sh"
# Linker syncs the live connection and active checkout, tests linking and link web queries.
FORGE_LINKER_TEST_TOKEN=$(sed -n 's/^FORGE_LINKER_TOKEN=//p' "$env_file") \
  FORGE_LINKER_TEST_SOURCE=$id FORGE_LINKER_TEST_REPOSITORY=$repo \
  FORGE_LINKER_TEST_REVISION=$revision \
  sh "$(dirname "$0")/linker-integration-test.sh"
second=$(jq -n --arg source "$id" --arg repo "$repo" --arg revision "$revision" \
  '{repository:{source:$source,path:$repo},reference:$revision,mode:"isolated"}' |
  checkout_api "$checkout_url/v1/checkouts" -d @-) || fail "create isolated checkout at commit"
second_id=$(echo "$second" | jq -r .id)
checkout_ids="$checkout_ids $second_id"
[ "$checkout_id" != "$second_id" ] || fail "checkout IDs reused"
echo "$second" | jq -e '.mode == "isolated"' >/dev/null || fail "isolated checkout mode"
checkout_api "$checkout_url/v1/checkouts/$second_id/status" |
  jq -e --arg revision "$revision" '.revision == $revision and (.files | length == 0)' >/dev/null || fail "isolated checkout status"
checkout_api "$checkout_url/v1/checkouts/$second_id/diff" |
  jq -e '(.staged // "") == "" and (.unstaged // "") == ""' >/dev/null || fail "isolated checkout diff"
checkout_api -X POST "$checkout_url/v1/checkouts/$checkout_id/retain" -d '{}' |
  jq -e '.state == "retained"' >/dev/null || fail "retain checkout"
for checkout_id in $checkout_ids; do
  checkout_api -X DELETE "$checkout_url/v1/checkouts/$checkout_id" >/dev/null || fail "remove checkout"
done
checkout_ids=""
# Remove failed startup attempts belonging to this test connection as well.
cleanup_checkouts
echo "ok: connected checkout create, inspect, diff, retain and remove"

api -X DELETE "$url/v1/connections/$id" >/dev/null || fail "remove connection"
trap - EXIT
api "$url/v1/connections" | jq -e --arg id "$id" 'all(.connections[]?; .id != $id)' >/dev/null ||
  fail "connection still listed after removal"
echo "ok: remove connection"
