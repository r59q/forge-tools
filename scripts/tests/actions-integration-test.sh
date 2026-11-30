#!/bin/sh
# Exercises the pipeline smoke test without a live stack or forge credentials.
set -eu
script="$(dirname "$0")/../actions-integration-test.sh"
mock=$(mktemp -d)
trap 'rm -rf "$mock"' EXIT
export PATH="$mock:$PATH"
export FORGE_ACTIONS_TEST_MANAGEMENT_TOKEN=management-test FORGE_ACTIONS_TEST_TOKEN=actions-test
export FORGE_ACTIONS_TEST_SOURCE=source FORGE_ACTIONS_TEST_REPOSITORY=owner/repo
export FORGE_ACTIONS_TEST_HOST=https://forge.example/subpath/ FORGE_TEST_TOKEN=forge-test

cat > "$mock/curl" <<'SH'
#!/bin/sh
set -eu
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) output=$2; shift ;;
    -H) header=$2; shift ;;
    -w|--proto|--data-urlencode) shift ;;
    http*) url=$1 ;;
  esac
  shift
done
response='{}'
status=200
case "$url" in
  http://127.0.0.1:8083/v1/pipelines)
    status=$LIST_STATUS
    response='{"configured":true,"pipelines":[{"ref":{"source":"source","repository":"owner/repo","id":"7"}}]}'
    ;;
  http://127.0.0.1:8083/v1/pipelines/7) response='{"ref":{"id":"7"}}' ;;
  http://127.0.0.1:8083/v1/pipelines/7/jobs)
    status=$JOBS_STATUS
    response='{"jobs":[{"pipelineId":"7","ref":{"id":"9"},"status":{"phase":"finished"}}]}'
    ;;
  http://127.0.0.1:8083/v1/jobs/9) response='{"ref":{"id":"9"}}' ;;
  http://127.0.0.1:8089/v1/jobs/9/log) response='{"text":"build output","truncated":false}' ;;
  http://127.0.0.1:8089/v1/pipelines/7/artifacts)
    echo artifacts >> "$CALLS"
    response='{"artifacts":[{"pipelineId":"7","ref":{"id":"11"},"availability":"available","size":"5"}]}'
    ;;
  http://127.0.0.1:8089/v1/artifacts/11/download) response='{"data":"YXJjaGl2ZQ=="}' ;;
  https://forge.example/subpath/api/v1/repos/owner/repo/actions/runs|\
  https://forge.example/subpath/api/v1/repos/owner/repo/actions/runs/7/jobs)
    [ "$header" = @- ]
    [ "$(cat)" = 'Authorization: token forge-test' ]
    echo native >> "$CALLS"
    status=$NATIVE_STATUS
    ;;
  *) echo "unexpected request: $url" >&2; exit 1 ;;
esac
printf '%s\n' "$response" > "$output"
printf '%s' "$status"
SH
chmod +x "$mock/curl"
export CALLS="$mock/calls"

check() {
  expected_status=$1 expected_calls=$2 expected_output=$3
  shift 3
  : > "$CALLS"
  status=0
  output=$(FORGE_ACTIONS_TEST_FORGE=$1 LIST_STATUS=$2 JOBS_STATUS=$3 NATIVE_STATUS=$4 sh "$script" 2>&1) || status=$?
  if [ "$status" = "$expected_status" ] && [ "$(cat "$CALLS")" = "$expected_calls" ] &&
    printf '%s\n' "$output" | grep -Fq "$expected_output"; then
    return
  fi
  printf 'Unexpected result for %s %s %s %s (exit %s)\n%s\n' "$1" "$2" "$3" "$4" "$status" "$output" >&2
  exit 1
}

check 0 native 'skip: list pipelines (Forgejo returned HTTP 404' forgejo 404 200 404
check 1 native 'list pipelines HTTP 404 (Forgejo returned HTTP 200)' forgejo 404 200 200
check 1 native 'list pipelines HTTP 404 (Forgejo returned HTTP 403)' forgejo 404 200 403
check 1 '' 'list pipelines HTTP 401' forgejo 401 200 404
check 1 '' 'list pipelines HTTP 500' forgejo 500 200 404
check 1 '' 'list pipelines HTTP 404' github 404 200 404
check 1 '' 'list pipelines HTTP 404' gitlab 404 200 404
check 0 artifacts 'ok: pipeline browsing' forgejo 200 200 404
check 0 'native
artifacts' 'skip: list pipeline jobs (Forgejo returned HTTP 404' forgejo 200 404 404
echo 'ok: Actions smoke check regression cases'
