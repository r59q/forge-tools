#!/bin/sh
# Tests the Actions and management endpoints using an existing test connection.
set -eu
actions_token=${FORGE_ACTIONS_TEST_TOKEN:?set FORGE_ACTIONS_TEST_TOKEN}
management_token=${FORGE_ACTIONS_TEST_MANAGEMENT_TOKEN:?set FORGE_ACTIONS_TEST_MANAGEMENT_TOKEN}
source=${FORGE_ACTIONS_TEST_SOURCE:?set FORGE_ACTIONS_TEST_SOURCE}
forge=${FORGE_ACTIONS_TEST_FORGE:?set FORGE_ACTIONS_TEST_FORGE}
repo=${FORGE_ACTIONS_TEST_REPOSITORY:?set FORGE_ACTIONS_TEST_REPOSITORY}
management=http://127.0.0.1:8083
actions=http://127.0.0.1:8089

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

body=$(mktemp)
trap 'rm -f "$body"' EXIT

forgejo_status() {
  host=${FORGE_ACTIONS_TEST_HOST:-codeberg.org}
  case "$host" in
    http://*|https://*) ;;
    *) host=https://$host ;;
  esac
  host=$(printf '%s' "$host" | sed 's:/*$::')
  repo_path=$(jq -nr --arg repo "$repo" '$repo | split("/") | map(@uri) | join("/")') || return 1
  printf 'Authorization: token %s\n' "$FORGE_TEST_TOKEN" |
    curl --disable --globoff --proto '=http,https' -sS -o /dev/null -w '%{http_code}' -H @- \
      "$host/api/v1/repos/$repo_path/actions/$1"
}

# Writes the response to $body. A false return means Forgejo itself confirmed
# the 404 for an endpoint that is absent in some releases or configurations.
get_actions() {
  operation=$1 token=$2 endpoint=$3 native_path=${4:-}
  code=$(curl -sS -o "$body" -w '%{http_code}' -H "Authorization: Bearer $token" \
    --get "$endpoint" --data-urlencode "source=$source" --data-urlencode "repository=$repo") ||
    fail "$operation request"
  if [ "$code" = 200 ]; then
    return 0
  fi
  if [ "$code" = 404 ] && [ "$forge" = forgejo ] && [ -n "$native_path" ]; then
    native_code=$(forgejo_status "$native_path") || fail "$operation: Forgejo probe failed"
    if [ "$native_code" = 404 ]; then
      echo "skip: $operation (Forgejo returned HTTP 404 for /actions/$native_path)"
      return 1
    fi
    fail "$operation HTTP 404 (Forgejo returned HTTP $native_code)"
  fi
  fail "$operation HTTP $code"
}

check_jobs() {
  if ! get_actions 'list pipeline jobs' "$management_token" "$management/v1/pipelines/$pipeline_id/jobs" \
    "runs/$pipeline_id/jobs"; then
    return
  fi
  jq -e --arg id "$pipeline_id" 'all(.jobs[]?; .pipelineId == $id)' "$body" >/dev/null ||
    fail "job pipeline identities"
  job_id=$(jq -r '[.jobs[]? | select(.status.phase == "finished")][0].ref.id // empty' "$body")
  if [ -z "$job_id" ]; then
    return
  fi
  if get_actions 'get job' "$management_token" "$management/v1/jobs/$job_id" "jobs/$job_id"; then
    jq -e --arg id "$job_id" '.ref.id == $id' "$body" >/dev/null || fail "get job identity"
  fi

  # Native retention may have removed a completed job's log.
  log_code=$(curl -sS -o "$body" -w '%{http_code}' -H "Authorization: Bearer $actions_token" \
    --get "$actions/v1/jobs/$job_id/log" --data-urlencode "source=$source" --data-urlencode "repository=$repo") ||
    fail "read job log"
  case "$log_code" in
    200)
      jq -e '(.text | type == "string") and (.truncated | type == "boolean")' "$body" >/dev/null ||
        fail "job log shape"
      ;;
    404) echo "skip: job log has expired or is unavailable" ;;
    *) fail "job log HTTP $log_code" ;;
  esac
}

check_artifacts() {
  if ! get_actions 'list artifacts' "$actions_token" "$actions/v1/pipelines/$pipeline_id/artifacts" \
    "runs/$pipeline_id/artifacts"; then
    return
  fi
  jq -e --arg id "$pipeline_id" 'all(.artifacts[]?; .pipelineId == $id)' "$body" >/dev/null ||
    fail "artifact pipeline identities"
  artifact_id=$(jq -r '[.artifacts[]? | select(.availability == "available" and (.size | tonumber) >= 0 and (.size | tonumber) <= 16777216)][0].ref.id // empty' "$body")
  if [ -n "$artifact_id" ]; then
    get_actions 'download artifact' "$actions_token" "$actions/v1/artifacts/$artifact_id/download"
    jq -e '.data | type == "string"' "$body" >/dev/null || fail "artifact download shape"
  fi
}

if ! get_actions 'list pipelines' "$management_token" "$management/v1/pipelines" runs; then
  exit 0
fi
jq -e --arg source "$source" --arg repo "$repo" \
  '.configured and all(.pipelines[]?; .ref.source == $source and .ref.repository == $repo and (.ref.id | length > 0))' \
  "$body" >/dev/null || fail "pipeline identities"
pipeline_id=$(jq -r '.pipelines[0].ref.id // empty' "$body")
if [ -z "$pipeline_id" ]; then
  echo "skip: no pipeline executions in this repository"
else
  get_actions 'get pipeline' "$management_token" "$management/v1/pipelines/$pipeline_id"
  jq -e --arg id "$pipeline_id" '.ref.id == $id' "$body" >/dev/null || fail "get pipeline identity"
  check_jobs
  check_artifacts
fi
echo "ok: pipeline browsing"
