#!/bin/sh
# Smoke test of forge-linker-service against a live forge connection and ready checkout.
# Verifies authentication, default catalog, live source sync, inline and catalog
# linking (Markdown, wikilinks, annotations, forge:// and web_url modes),
# ambiguity handling, on-demand commit lookup, write-back, and link web queries.
set -eu
: "${FORGE_LINKER_TEST_TOKEN:?set FORGE_LINKER_TEST_TOKEN}"
: "${FORGE_LINKER_TEST_SOURCE:?set FORGE_LINKER_TEST_SOURCE}"
: "${FORGE_LINKER_TEST_REPOSITORY:?set FORGE_LINKER_TEST_REPOSITORY}"
: "${FORGE_LINKER_TEST_REVISION:?set FORGE_LINKER_TEST_REVISION}"
url=${FORGE_LINKER_TEST_URL:-http://127.0.0.1:8101}
catalog=integration-test
api() { curl -fsS -H "Authorization: Bearer $FORGE_LINKER_TEST_TOKEN" -H 'Content-Type: application/json' "$@"; }
fail() {
  echo "FAIL: $*" >&2
  exit 1
}

# Wait until linker answers on /v1/catalogs.
i=0
until api -o /dev/null "$url/v1/catalogs" 2>/dev/null; do
  i=$((i + 1))
  [ "$i" -lt 60 ] || fail "linker did not start"
  sleep 2
done

# Verify authentication boundaries.
[ "$(curl -sS -o /dev/null -w '%{http_code}' "$url/v1/catalogs")" = 401 ] ||
  fail "linker accepted unauthenticated request"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer invalid-token' "$url/v1/catalogs")" = 401 ] ||
  fail "linker accepted invalid token"
echo "ok: linker authentication"

# Pre-configured default catalog exists on startup.
api "$url/v1/catalogs/default" | jq -e '.catalog.name == "default"' >/dev/null ||
  fail "default catalog missing"

cleanup() {
  api -X DELETE "$url/v1/catalogs/$catalog" >/dev/null 2>&1 || true
}
cleanup
trap cleanup EXIT

api -X POST "$url/v1/catalogs" -d "{\"name\":\"$catalog\"}" |
  jq -e --arg c "$catalog" '.catalog.name == $c' >/dev/null || fail "create linker catalog"

# Sync live forge sources (retries briefly if reactor triggered a concurrent sync).
i=0
while :; do
  sync_out=$(curl -sS -w '\n%{http_code}' -H "Authorization: Bearer $FORGE_LINKER_TEST_TOKEN" \
    -H 'Content-Type: application/json' -X POST "$url/v1/catalogs/$catalog:sync" -d '{}') ||
    fail "trigger linker sync"
  sync_code=$(printf '%s\n' "$sync_out" | tail -n 1)
  sync_body=$(printf '%s\n' "$sync_out" | sed '$d')
  if [ "$sync_code" = 200 ]; then
    break
  fi
  if [ "$sync_code" = 409 ] && [ "$i" -lt 15 ]; then
    i=$((i + 1))
    sleep 1
    continue
  fi
  fail "trigger linker sync: HTTP $sync_code ($sync_body)"
done
printf '%s\n' "$sync_body" | jq -e '.status.state == "succeeded"' >/dev/null ||
  fail "linker catalog sync failed: $sync_body"
api "$url/v1/catalogs/$catalog/sync" | jq -e '.status.state == "succeeded"' >/dev/null ||
  fail "get linker sync status"

targets=$(api "$url/v1/catalogs/$catalog/targets") || fail "list synced linker targets"
printf '%s\n' "$targets" | jq -e --arg s "$FORGE_LINKER_TEST_SOURCE" --arg r "$FORGE_LINKER_TEST_REPOSITORY" \
  'any(.targets[]?; .id.kind == "repository" and .connection == $s and .repository == $r)' >/dev/null ||
  fail "synced targets missing repository $FORGE_LINKER_TEST_REPOSITORY"
file_path=$(printf '%s\n' "$targets" | jq -r --arg s "$FORGE_LINKER_TEST_SOURCE" --arg r "$FORGE_LINKER_TEST_REPOSITORY" \
  '[.targets[]? | select(.id.kind == "file" and .connection == $s and .repository == $r and (.id.path | test("^[A-Za-z0-9]")) and ((.id.path | contains("/")) or (.id.path | contains("."))))][0].id.path // empty')
[ -n "$file_path" ] || fail "synced targets missing checkout files for $FORGE_LINKER_TEST_REPOSITORY"
repo_uri=$(printf '%s\n' "$targets" | jq -r --arg s "$FORGE_LINKER_TEST_SOURCE" --arg r "$FORGE_LINKER_TEST_REPOSITORY" \
  '[.targets[]? | select(.id.kind == "repository" and .connection == $s and .repository == $r)][0].id.uri')
repo_web_url=$(printf '%s\n' "$targets" | jq -r --arg s "$FORGE_LINKER_TEST_SOURCE" --arg r "$FORGE_LINKER_TEST_REPOSITORY" \
  '[.targets[]? | select(.id.kind == "repository" and .connection == $s and .repository == $r)][0].webUrl // empty')
echo "ok: linker syncs live repository and checkout files ($file_path)"

# Inline linking: Markdown skip zones, wikilinks, forge:// vs web_url, ambiguity, and unresolved refs.
inline_text=$(printf 'See #42, [[Linking]], ambiguous #7, and [[Missing]].\n```\n#42 stays plain\n```')
inline_targets='[
  {"id":{"kind":"issue","repository":"gh/org/a","ref":"42"},"title":"Issue 42","webUrl":"https://example.test/org/a/issues/42","repository":"org/a"},
  {"id":{"kind":"concept","concept":"heading:linking"},"title":"Linking"},
  {"id":{"kind":"issue","repository":"gh/org/a","ref":"7"},"title":"Repo A #7","repository":"org/a"},
  {"id":{"kind":"issue","repository":"gh/org/b","ref":"7"},"title":"Repo B #7","repository":"org/b"}
]'
inline_forge=$(jq -nc --arg text "$inline_text" --argjson targets "$inline_targets" \
  '{options:{text:$text,destinationMode:"canonical"},targets:$targets}' |
  api -X POST "$url/v1/link:inline" -d @-) || fail "inline link canonical"
printf '%s\n' "$inline_forge" | jq -e '
  (.rendered | contains("[#42](forge://issue/gh%2Forg%2Fa/42)")) and
  (.rendered | contains("[Linking](forge://concept/heading:linking)")) and
  (.rendered | contains("```\n#42 stays plain\n```")) and
  (.rendered | contains("ambiguous #7,")) and
  any(.annotations[]?; .matchedText == "#7" and .status == "ambiguous" and (.candidates | length) == 2) and
  any(.unresolvedRefs[]?; .rawRef == "Missing")
' >/dev/null || fail "inline link forge_uri assertions: $inline_forge"

inline_web=$(jq -nc --arg text "$inline_text" --argjson targets "$inline_targets" \
  '{options:{text:$text,destinationMode:"web_url"},targets:$targets}' |
  api -X POST "$url/v1/link:inline" -d @-) || fail "inline link web_url"
printf '%s\n' "$inline_web" | jq -e '
  (.rendered | contains("[#42](https://example.test/org/a/issues/42)")) and
  (.rendered | contains("[Linking](forge://concept/heading:linking)"))
' >/dev/null || fail "inline link web_url assertions: $inline_web"
echo "ok: linker inline Markdown, wikilinks, ambiguity, and destination modes"

# Upsert a manual concept target into the live synced catalog, then link with write-back + on-demand commit SHA.
concept_uri='forge://concept/heading:integration-linker'
jq -nc --arg s "$FORGE_LINKER_TEST_SOURCE" --arg r "$FORGE_LINKER_TEST_REPOSITORY" \
  '{targets:[{id:{kind:"concept",concept:"heading:integration-linker"},title:"Integration Linker",connection:$s,repository:$r}]}' |
  api -X POST "$url/v1/catalogs/$catalog/targets:upsert" -d @- >/dev/null ||
  fail "upsert manual concept target"

commit_ref=$(printf '%s' "$FORGE_LINKER_TEST_REVISION" | cut -c1-12)
case "$commit_ref" in
  *[0-9]*[a-f]* | *[a-f]*[0-9]*) ;;
  *) commit_ref=$FORGE_LINKER_TEST_REVISION ;;
esac
source_node=$(jq -nc --arg repo "$FORGE_LINKER_TEST_SOURCE/$FORGE_LINKER_TEST_REPOSITORY" \
  '{id:{kind:"file",repository:$repo,path:"integration-linker-note.md"},label:"Integration Linker Note"}')
cat_text="Repo $FORGE_LINKER_TEST_REPOSITORY at $commit_ref updates $file_path:1 for [[Integration Linker]]."

cat_res=$(jq -nc --arg text "$cat_text" --arg c "$catalog" --arg s "$FORGE_LINKER_TEST_SOURCE" \
  --arg r "$FORGE_LINKER_TEST_REPOSITORY" --argjson src "$source_node" \
  '{options:{
    text:$text,
    destinationMode:"web_url",
    allowOnDemandLookup:true,
    writeBack:true,
    source:$src,
    scope:{catalogs:[$c],connections:[$s],repositories:[$r],primaryRepository:$r}
  }}' | api -X POST "$url/v1/link" -d @-) || fail "catalog link with write-back"

printf '%s\n' "$cat_res" | jq -e --arg sha "$FORGE_LINKER_TEST_REVISION" --arg fp "$file_path" --arg curi "$concept_uri" '
  ((.unresolvedRefs // []) | length) == 0 and
  any(.annotations[]?; .status == "resolved" and .target.id.kind == "repository") and
  any(.annotations[]?; .status == "resolved" and .target.id.kind == "commit" and .target.id.ref == $sha) and
  any(.annotations[]?; .status == "resolved" and .target.id.kind == "line-range" and .target.id.path == $fp) and
  any(.annotations[]?; .status == "resolved" and .target.uri == $curi)
' >/dev/null || fail "catalog link assertions: $cat_res"
if [ -n "$repo_web_url" ]; then
  printf '%s\n' "$cat_res" | jq -e --arg w "$repo_web_url" '.rendered | contains($w)' >/dev/null ||
    fail "catalog web_url rendering missing $repo_web_url"
fi
echo "ok: linker catalog linking, on-demand commit SHA lookup, and write-back"

# Verify forward links, backlinks with excerpts, DirectView, and ExpandedView.
source_id=$(printf '%s' "$source_node" | jq -c '.id')
jq -nc --argjson node "$source_id" '{node:$node}' | api -X POST "$url/v1/web:forwardLinks" -d @- |
  jq -e '(.links | length) >= 4 and all(.links[]; (.link.occurrence.excerpt | length) > 0)' >/dev/null ||
  fail "forwardLinks query"

jq -nc --arg uri "$repo_uri" '{node:{uri:$uri}}' | api -X POST "$url/v1/web:backlinks" -d @- |
  jq -e 'any(.links[]?; .from.label == "Integration Linker Note" and (.link.occurrence.excerpt | length) > 0)' >/dev/null ||
  fail "backlinks query for repository"

jq -nc --argjson focus "$source_id" '{focus:$focus}' | api -X POST "$url/v1/web:directView" -d @- |
  jq -e '.found == true and (.nodes | length) >= 5 and (.links | length) >= 4' >/dev/null ||
  fail "directView query"

jq -nc --arg uri "$repo_uri" '{focus:{uri:$uri},maxDepth:2}' | api -X POST "$url/v1/web:expandedView" -d @- |
  jq -e --arg curi "$concept_uri" '.found == true and (.nodes | length) >= 5 and any(.nodes[]?; .id.uri == $curi)' >/dev/null ||
  fail "expandedView query"
echo "ok: linker forward links, backlinks, directView, and expandedView"

# Delete test catalog and verify it is gone.
api -X DELETE "$url/v1/catalogs/$catalog" >/dev/null || fail "delete linker catalog"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $FORGE_LINKER_TEST_TOKEN" \
  "$url/v1/catalogs/$catalog")" = 404 ] || fail "linker catalog still exists after delete"
trap - EXIT
echo "ok: linker deletes catalog"
