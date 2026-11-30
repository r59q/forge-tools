#!/usr/bin/env bash
# Checks the production Agents service with disposable Docker volumes.
set -euo pipefail

image=${1:?usage: agents-volume-test.sh IMAGE}
repo=$(cd "$(dirname "$0")/.." && pwd)
base="$repo/deploy/prod/compose.yaml"
work=$(mktemp -d)
project="agents-volume-test-${work##*.}"
project=${project,,}
image_container=

compose() {
  timeout 60s docker compose --project-name "$project" --env-file "$work/env" \
    -f "$base" -f "$work/override.yaml" "$@"
}

cleanup() {
  local status=$?
  if (( status != 0 )); then
    compose logs --no-color agents >&2 || true
  fi
  compose down --volumes || true
  if [[ -n $image_container ]]; then
    docker rm -v "$image_container" >/dev/null || true
  fi
  rm -rf -- "$work"
}
trap cleanup EXIT

# Supply dummy values for required interpolation throughout the production model.
grep -oE '\$\{[A-Z_]+:\?' "$base" |
  sed -E 's/\$\{([A-Z_]+):\?/\1=volume-test.invalid/' | sort -u > "$work/env"
export AGENTS_VOLUME_TEST_IMAGE="$image"
cat > "$work/override.yaml" <<'YAML'
services:
  agents:
    image: ${AGENTS_VOLUME_TEST_IMAGE:?set by the test}
    pull_policy: never
    restart: "no"
    environment:
      FORGE_AGENTS_TOKEN: volume-test-token
      FORGE_AGENTS_CHECKOUTS_TOKEN: volume-test-checkouts-token
      ANTHROPIC_API_KEY: ""
      OPENAI_API_KEY: ""
      GEMINI_API_KEY: ""
networks:
  proxy:
    external: false
YAML

api() {
  compose exec -T agents node -e '
    const [method, body] = process.argv.slice(1)
    const headers = {
      Authorization: "Bearer " + process.env.FORGE_AGENTS_TOKEN,
      "Content-Type": "application/json"
    }
    fetch("http://127.0.0.1:8080/v1/agents", {
      method, headers, body, signal: AbortSignal.timeout(3000)
    }).then(async response => {
      if (!response.ok) throw new Error("HTTP " + response.status)
      console.log(await response.text())
    }).catch(error => {
      console.error(error)
      process.exitCode = 1
    })
  ' "$@"
}

wait_for_agents() {
  local attempt
  for ((attempt = 0; attempt < 30; attempt++)); do
    if api GET 2>/dev/null; then
      return
    fi
    sleep 1
  done
  api GET
}

assert_private_volume() {
  local metadata
  metadata=$(compose exec -T agents stat -c '%a %u:%g' /agents-data)
  printf '%s volume /agents-data: %s\n' "$1" "$metadata"
  [[ $metadata == "700 65532:65532" ]]
  compose exec -T agents sh -ec '
    test "$(id -u):$(id -g)" = 65532:65532
    probe=$(mktemp /agents-data/.write-test.XXXXXX)
    rm "$probe"
  '
}

edit_volume_root() {
  compose run --rm --no-deps -T --user 0:0 --entrypoint /bin/sh agents -ec "$1"
}

# docker export shows the image directory underneath the declared VOLUME.
image_container=$(docker create "$image")
metadata=$(docker export "$image_container" | tar --numeric-owner -tvf - agents-data)
printf 'Image /agents-data: %s\n' "$metadata"
[[ $metadata == "drwx------ 65532/65532 "* ]]

compose up -d --no-deps agents
wait_for_agents | jq -e '(.agents // []) == []'
assert_private_volume fresh
agent_id=$(api POST '{"client":"codex"}' | jq -er '.id')
compose stop agents

# The seeded SQLite store makes this a populated volume, so Docker skips copy-up.
edit_volume_root 'chmod 0755 /agents-data && chown 0:0 /agents-data'
metadata=$(edit_volume_root "stat -c '%a %u:%g' /agents-data")
printf 'Reused volume before recovery /agents-data: %s\n' "$metadata"
[[ $metadata == "755 0:0" ]]
status=0
output=$(compose run --rm --no-deps -T agents 2>&1) || status=$?
printf '%s\n' "$output"
[[ $status == 1 && $output == *"data directory must not be accessible to group or others (mode -rwxr-xr-x)"* ]]

for attempt in 1 2; do
  edit_volume_root 'chmod 0700 /agents-data && chown 65532:65532 /agents-data'
  compose up -d --no-deps --force-recreate agents
  wait_for_agents | jq -e --arg id "$agent_id" '[.agents[].id] == [$id]'
  assert_private_volume recovered
  compose stop agents
done
