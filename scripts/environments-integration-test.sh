#!/bin/sh
# Exercises the forge-environments service public REST API as a scripted AI agent.
#
# Required:
#   FORGE_ENVIRONMENTS_TEST_TOKEN        bearer token for forge-environments-service
# Optional:
#   FORGE_ENVIRONMENTS_TEST_URL          service base URL (default http://127.0.0.1:8099)
#   FORGE_ENVIRONMENTS_TEST_VENDOR       rental vendor to exercise (e.g. daytona);
#                                        when unset, verifies safe mode only
#   FORGE_ENVIRONMENTS_TEST_DEMO_PORT    port for the demo HTTP service (default 18080)
#   FORGE_ENVIRONMENTS_TEST_DEMO_BIND    bind address for demo HTTP service (default 127.0.0.1)
#   FORGE_ENVIRONMENTS_TEST_SOURCE       connector source ID for native forge checks
#   FORGE_ENVIRONMENTS_TEST_FORGE        github, gitlab or forgejo
#   FORGE_ENVIRONMENTS_TEST_REPOSITORY   repository path, e.g. owner/repo
#
# Needs curl and jq.
set -eu

: "${FORGE_ENVIRONMENTS_TEST_TOKEN:?set FORGE_ENVIRONMENTS_TEST_TOKEN}"
url=${FORGE_ENVIRONMENTS_TEST_URL:-http://127.0.0.1:8099}
vendor=${FORGE_ENVIRONMENTS_TEST_VENDOR:-}
demo_port=${FORGE_ENVIRONMENTS_TEST_DEMO_PORT:-18080}
demo_bind=${FORGE_ENVIRONMENTS_TEST_DEMO_BIND:-127.0.0.1}
source=${FORGE_ENVIRONMENTS_TEST_SOURCE:-}
forge=${FORGE_ENVIRONMENTS_TEST_FORGE:-}
repo=${FORGE_ENVIRONMENTS_TEST_REPOSITORY:-}

resource_id=""
demo_id=""
body=$(mktemp)

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

api_code() {
  curl -sS -o "$body" -w '%{http_code}' -H "Authorization: Bearer $FORGE_ENVIRONMENTS_TEST_TOKEN" "$@"
}

cleanup() {
  if [ -n "$demo_id" ] && [ -n "$resource_id" ]; then
    curl -sS -o /dev/null -H "Authorization: Bearer $FORGE_ENVIRONMENTS_TEST_TOKEN" \
      -X DELETE "$url/v1/resources/$resource_id/demos/$demo_id" 2>/dev/null || true
  fi
  if [ -n "$resource_id" ]; then
    curl -sS -o /dev/null -H "Authorization: Bearer $FORGE_ENVIRONMENTS_TEST_TOKEN" \
      -X DELETE "$url/v1/resources/$resource_id" 2>/dev/null || true
  fi
  rm -f "$body"
}
trap cleanup EXIT

future_utc_timestamp() {
  date -u -d '+10 minutes' +%Y-%m-%dT%H:%M:%SZ 2>/dev/null ||
    date -u -v+10M +%Y-%m-%dT%H:%M:%SZ
}

# Wait until the service answers and enforces authentication.
i=0
while :; do
  code=$(curl -sS -o /dev/null -w '%{http_code}' "$url/v1/resources/readiness-probe" 2>/dev/null || echo 000)
  if [ "$code" = 401 ]; then
    break
  fi
  i=$((i + 1))
  [ "$i" -lt 60 ] || fail "environments service did not start (last HTTP $code)"
  sleep 1
done

# Authorization checks: reject missing and invalid tokens, accept valid token.
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer invalid-token' "$url/v1/resources/00000000000000000000000000000000")" = 401 ] ||
  fail "environments accepted invalid bearer token"
code=$(api_code "$url/v1/resources/00000000000000000000000000000000")
[ "$code" = 404 ] || fail "authenticated probe expected HTTP 404, got $code"
echo "ok: environments authorization"

# Native forge environment path check when a connector source is provided.
if [ -n "$source" ]; then
  [ -n "$forge" ] || fail "FORGE_ENVIRONMENTS_TEST_FORGE is required with FORGE_ENVIRONMENTS_TEST_SOURCE"
  [ -n "$repo" ] || fail "FORGE_ENVIRONMENTS_TEST_REPOSITORY is required with FORGE_ENVIRONMENTS_TEST_SOURCE"

  repo_encoded=$(jq -nr --arg r "$repo" '$r | @uri')
  env_url="$url/v1/sources/$source/repositories/$repo_encoded/environments/forge-environments-probe"

  # Connector client registration by management may still be finishing.
  i=0
  while :; do
    code=$(api_code "$env_url")
    if [ "$code" != 503 ]; then
      break
    fi
    i=$((i + 1))
    [ "$i" -lt 30 ] || fail "environments connector did not become ready"
    sleep 1
  done

  case "$forge" in
    github)
      if [ "$code" != 404 ] && [ "$code" != 200 ]; then
        fail "native github probe expected HTTP 404 or 200, got $code"
      fi
      list_code=$(api_code "$url/v1/sources/$source/repositories/$repo_encoded/environments")
      [ "$list_code" = 200 ] || fail "native github list expected HTTP 200, got $list_code"
      stop_code=$(api_code -X POST -H 'Content-Type: application/json' -d '{}' "$env_url:stop")
      [ "$stop_code" = 501 ] || fail "native github stop expected HTTP 501, got $stop_code"
      echo "ok: environments native github path, list and unsupported stop"
      ;;
    gitlab | forgejo)
      [ "$code" = 501 ] || fail "native $forge probe expected HTTP 501, got $code"
      echo "ok: environments native $forge explicitly unsupported"
      ;;
    *)
      fail "unknown forge kind: $forge"
      ;;
  esac
  src_code=$(api_code "$url/v1/sources")
  [ "$src_code" = 200 ] || fail "list native sources expected HTTP 200, got $src_code"
  jq -e --arg s "$source" 'any(.sources[]?; .id == $s)' "$body" >/dev/null ||
    fail "configured source $source missing from /v1/sources"
fi

# Safe mode: when no vendor is configured, rented resource creation returns 404.
if [ -z "$vendor" ]; then
  code=$(jq -n '{vendor:"daytona",segment:"SEGMENT_ON_DEMAND",spec:{name:"safe-mode-probe"}}' |
    api_code -X POST -H 'Content-Type: application/json' -d @- "$url/v1/resources")
  [ "$code" = 404 ] || fail "safe mode create resource expected HTTP 404, got $code"
  echo "ok: environments safe mode rejects rental without configured vendor"
  exit 0
fi

# 1. Provision an on-demand rental with an explicit deadline.
deadline=$(future_utc_timestamp)
code=$(jq -n --arg vendor "$vendor" --arg deadline "$deadline" \
  '{vendor:$vendor,segment:"SEGMENT_ON_DEMAND",spec:{name:"agent-demo-rental"},expiresAt:$deadline}' |
  api_code -X POST -H 'Content-Type: application/json' -d @- "$url/v1/resources")
[ "$code" = 200 ] || fail "create on-demand resource failed (HTTP $code)"
resource_id=$(jq -er '.resource.id' "$body") || fail "missing resource id"
jq -e --arg vendor "$vendor" \
  '.resource.vendor == $vendor
    and .resource.segment == "SEGMENT_ON_DEMAND"
    and .resource.state == "running"
    and (.resource.expiresAt | length > 0)' "$body" >/dev/null ||
  fail "unexpected created resource shape"

code=$(api_code "$url/v1/resources/$resource_id")
[ "$code" = 200 ] || fail "inspect resource failed (HTTP $code)"
jq -e --arg id "$resource_id" \
  '.resource.id == $id and (.expired // false) == false' "$body" >/dev/null ||
  fail "unexpected inspect resource shape"

code=$(api_code "$url/v1/resources")
[ "$code" = 200 ] || fail "list resources failed (HTTP $code)"
jq -e --arg id "$resource_id" 'any(.resources[]?; .id == $id)' "$body" >/dev/null ||
  fail "created resource missing from /v1/resources"
echo "ok: environments on-demand rental created with deadline"

# 2. Stage and run a small build and test workload, then verify its result.
build_script='set -eu
printf "hello from forge-environments agent demo\n" > agent-demo/index.html
grep -Fq "hello from forge-environments agent demo" agent-demo/index.html
printf "BUILD_TEST_OK\n"
'
code=$(jq -n --arg script "$build_script" \
  '{command:["sh","agent-demo/build.sh"],
    files:{"agent-demo/build.sh":($script | @base64)},timeout:"30s"}' |
  api_code -X POST -H 'Content-Type: application/json' -d @- "$url/v1/resources/$resource_id:runWorkload")
[ "$code" = 200 ] || fail "build workload failed (HTTP $code)"
jq -e '(.exitCode // 0) == 0 and ((.stdout // "" | @base64d) | contains("BUILD_TEST_OK"))' "$body" >/dev/null ||
  fail "unexpected build workload output"
echo "ok: environments staged build and test workload"

# 3. Start a background demo HTTP service inside the rental serving the built artifact.
start_cmd=$(cat <<EOF
if command -v python3 >/dev/null 2>&1; then
  exec python3 -m http.server $demo_port --bind $demo_bind --directory agent-demo
elif command -v node >/dev/null 2>&1; then
  exec node -e "const h=require('http'),f=require('fs');h.createServer((q,r)=>{r.end(f.readFileSync('agent-demo/index.html'))}).listen($demo_port,'$demo_bind')"
else
  echo "no http server runtime" >&2
  exit 1
fi
EOF
)
code=$(jq -n --arg cmd "$start_cmd" \
  '{command:["sh","-c",$cmd],background:true,timeout:"30s"}' |
  api_code -X POST -H 'Content-Type: application/json' -d @- "$url/v1/resources/$resource_id:runWorkload")
[ "$code" = 200 ] || fail "start demo service workload failed (HTTP $code)"
jq -e '.background == true and (.processId | length > 0)' "$body" >/dev/null ||
  fail "unexpected background service response"

# 4. Open a temporary demo link and fetch the demo response without credentials.
code=$(jq -n --argjson port "$demo_port" \
  '{port:$port,protocol:"http",name:"agent-demo"}' |
  api_code -X POST -H 'Content-Type: application/json' -d @- "$url/v1/resources/$resource_id/demos")
[ "$code" = 200 ] || fail "create demo failed (HTTP $code)"
demo_id=$(jq -er '.demo.id' "$body") || fail "missing demo id"
demo_url=$(jq -er '.demo.url' "$body") || fail "missing demo url"
jq -e --argjson port "$demo_port" \
  '.demo.port == $port
    and .demo.access == "bearer_link"
    and (.demo.expiresAt | length > 0)' "$body" >/dev/null ||
  fail "unexpected demo response"

i=0
while :; do
  demo_code=$(curl -sS -o "$body" -w '%{http_code}' "$demo_url" 2>/dev/null || echo 000)
  if [ "$demo_code" = 200 ] && grep -Fq "hello from forge-environments agent demo" "$body"; then
    break
  fi
  i=$((i + 1))
  [ "$i" -lt 20 ] || fail "demo URL did not serve expected response (last HTTP $demo_code)"
  sleep 0.25
done
echo "ok: environments demo service reachable via temporary link"

# Optional failure injection to verify cleanup-on-failure in tests.
if [ "${FORGE_ENVIRONMENTS_TEST_FAIL_AFTER_DEMO:-}" = 1 ]; then
  fail "injected failure after demo verification"
fi

# 5. Close demo and verify loss of demo access.
code=$(api_code -X DELETE "$url/v1/resources/$resource_id/demos/$demo_id")
[ "$code" = 200 ] || fail "delete demo failed (HTTP $code)"
demo_id=""

after_demo_code=$(curl -sS -o /dev/null -w '%{http_code}' "$demo_url" 2>/dev/null || echo 000)
[ "$after_demo_code" != 200 ] || fail "demo URL still accessible after close"
echo "ok: environments demo closed and access revoked"

# 6. Exercise stop and restart on the rental before deletion.
code=$(api_code -X POST -H 'Content-Type: application/json' -d '{}' "$url/v1/resources/$resource_id:stop")
[ "$code" = 200 ] || fail "stop resource failed (HTTP $code)"
jq -e '.resource.state == "stopped"' "$body" >/dev/null || fail "expected stopped state"

code=$(api_code -X POST -H 'Content-Type: application/json' -d '{}' "$url/v1/resources/$resource_id:restart")
[ "$code" = 200 ] || fail "restart resource failed (HTTP $code)"
jq -e '.resource.state == "running"' "$body" >/dev/null || fail "expected running state after restart"
echo "ok: environments rental stopped and restarted"

# 7. Delete rental and verify resource cleanup.
deleted_id=$resource_id
code=$(api_code -X DELETE "$url/v1/resources/$deleted_id")
[ "$code" = 200 ] || fail "delete resource failed (HTTP $code)"
resource_id=""

code=$(api_code "$url/v1/resources/$deleted_id")
[ "$code" = 404 ] || fail "deleted resource still found (HTTP $code)"
code=$(api_code "$url/v1/resources")
[ "$code" = 200 ] || fail "list resources after delete failed (HTTP $code)"
jq -e --arg id "$deleted_id" 'all(.resources[]?; .id != $id)' "$body" >/dev/null ||
  fail "deleted resource still listed in /v1/resources"
echo "ok: environments rental deleted and cleaned up"
