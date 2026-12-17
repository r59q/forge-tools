#!/bin/sh
# Exercises scripts/environments-integration-test.sh end-to-end against the real
# forge-environments-service binary and a disposable local fake upstream.
# Requires Go, curl and jq; uses no real vendor keys, forge tokens or Docker.
set -eu

repo_root=$(cd "$(dirname "$0")/../.." && pwd)
script="$repo_root/scripts/environments-integration-test.sh"
tmp=$(mktemp -d)
fake_pid=""
svc_pid=""

cleanup() {
  if [ -n "$svc_pid" ]; then
    kill "$svc_pid" 2>/dev/null || true
    wait "$svc_pid" 2>/dev/null || true
  fi
  if [ -n "$fake_pid" ]; then
    kill "$fake_pid" 2>/dev/null || true
    wait "$fake_pid" 2>/dev/null || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

stop_service() {
  if [ -n "$svc_pid" ]; then
    kill "$svc_pid" 2>/dev/null || true
    wait "$svc_pid" 2>/dev/null || true
    svc_pid=""
  fi
}

# Build the real service binary and the disposable fake upstream.
(cd "$repo_root/forge-environments/service" &&
  go build -o "$tmp/forge-environments-service" ./cmd/forge-environments-service)
go build -o "$tmp/fake-upstream" "$repo_root/scripts/testdata/environments/fake_upstream.go"

service_token="synthetic-service-token-0123456789abcdef"
connector_token="synthetic-connector-token-0123456789abcdef"
daytona_key="dtn_synthetic_key_0123456789abcdef"

# Start the disposable fake Daytona + forge-connector upstream.
"$tmp/fake-upstream" \
  -listen 127.0.0.1:0 \
  -url-file "$tmp/fake.url" \
  -daytona-key "$daytona_key" \
  -connector-token "$connector_token" >"$tmp/fake.log" 2>&1 &
fake_pid=$!

i=0
until [ -s "$tmp/fake.url" ]; do
  i=$((i + 1))
  [ "$i" -lt 50 ] || fail "fake upstream did not start"
  sleep 0.1
done
fake_url=$(tr -d '\r\n' < "$tmp/fake.url")

http_addr="127.0.0.1:18099"
grpc_addr="127.0.0.1:19109"
svc_url="http://$http_addr"
mkdir -p "$tmp/data-safe" "$tmp/data-daytona"

# 1. Safe mode (no vendor key): verifies auth, native unsupported forge, and 404 on rental.
FORGE_ENVIRONMENTS_TOKEN="$service_token" \
  FORGE_ENVIRONMENTS_CONNECTOR_TOKEN="$connector_token" \
  "$tmp/forge-environments-service" \
    --http-listen "$http_addr" \
    --grpc-listen "$grpc_addr" \
    --data-dir "$tmp/data-safe" \
    --connector-url "$fake_url/connector" >"$tmp/svc-safe.log" 2>&1 &
svc_pid=$!

FORGE_ENVIRONMENTS_TEST_TOKEN="$service_token" \
  FORGE_ENVIRONMENTS_TEST_URL="$svc_url" \
  FORGE_ENVIRONMENTS_TEST_SOURCE=gl \
  FORGE_ENVIRONMENTS_TEST_FORGE=gitlab \
  FORGE_ENVIRONMENTS_TEST_REPOSITORY=owner/repo \
  sh "$script"

FORGE_ENVIRONMENTS_TEST_TOKEN="$service_token" \
  FORGE_ENVIRONMENTS_TEST_URL="$svc_url" \
  FORGE_ENVIRONMENTS_TEST_SOURCE=fj \
  FORGE_ENVIRONMENTS_TEST_FORGE=forgejo \
  FORGE_ENVIRONMENTS_TEST_REPOSITORY=owner/repo \
  sh "$script"

stop_service

# 2. Fake Daytona mode: exercises the full AI agent build + demo + cleanup journey.
FORGE_ENVIRONMENTS_TOKEN="$service_token" \
  FORGE_ENVIRONMENTS_CONNECTOR_TOKEN="$connector_token" \
  FORGE_ENVIRONMENTS_DAYTONA_API_KEY="$daytona_key" \
  "$tmp/forge-environments-service" \
    --http-listen "$http_addr" \
    --grpc-listen "$grpc_addr" \
    --data-dir "$tmp/data-daytona" \
    --connector-url "$fake_url/connector" \
    --vendor daytona \
    --daytona-api-url "$fake_url/api" \
    --daytona-poll-interval 100ms >"$tmp/svc-daytona.log" 2>&1 &
svc_pid=$!

FORGE_ENVIRONMENTS_TEST_TOKEN="$service_token" \
  FORGE_ENVIRONMENTS_TEST_URL="$svc_url" \
  FORGE_ENVIRONMENTS_TEST_VENDOR=daytona \
  FORGE_ENVIRONMENTS_TEST_DEMO_PORT=18081 \
  FORGE_ENVIRONMENTS_TEST_SOURCE=gh \
  FORGE_ENVIRONMENTS_TEST_FORGE=github \
  FORGE_ENVIRONMENTS_TEST_REPOSITORY=owner/repo \
  sh "$script"

# Verify zero leaked sandboxes or demos after happy path.
curl -fsS "$fake_url/_debug/state" |
  jq -e '.activeSandboxes == 0 and .activePreviews == 0 and .deletedSandboxes == 1 and .revokedPreviews == 1' >/dev/null ||
  fail "unexpected upstream state after happy path: $(curl -sS "$fake_url/_debug/state")"

# 3. Verify cleanup on test failure (injected failure after demo verification).
status=0
FORGE_ENVIRONMENTS_TEST_TOKEN="$service_token" \
  FORGE_ENVIRONMENTS_TEST_URL="$svc_url" \
  FORGE_ENVIRONMENTS_TEST_VENDOR=daytona \
  FORGE_ENVIRONMENTS_TEST_DEMO_PORT=18082 \
  FORGE_ENVIRONMENTS_TEST_FAIL_AFTER_DEMO=1 \
  sh "$script" >"$tmp/fail.log" 2>&1 || status=$?
[ "$status" -ne 0 ] || fail "expected injected failure run to exit nonzero"

curl -fsS "$fake_url/_debug/state" |
  jq -e '.activeSandboxes == 0 and .activePreviews == 0 and .deletedSandboxes == 2 and .revokedPreviews == 2' >/dev/null ||
  fail "leaked sandbox or demo after test failure: $(curl -sS "$fake_url/_debug/state")"
echo "ok: environments cleanup verified on test failure"
