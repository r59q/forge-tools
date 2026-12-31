#!/bin/sh
# Exercises forge-users-service end-to-end against a disposable local fake OIDC
# and GitHub OAuth2 server: first-admin bootstrap claim & invalidation, closed
# registration, invite and allowlist onboarding, HttpOnly/SameSite=Lax cookies,
# ResolveSession, logout/revocation, and admin vs member enforcement.
# Requires Go, curl and jq; makes zero external network calls.
set -eu

repo_root=$(cd "$(dirname "$0")/../.." && pwd)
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

# Build the real service binary and the disposable fake OIDC/GitHub server.
(cd "$repo_root/forge-users/service" &&
  go build -o "$tmp/forge-users-service" ./cmd/forge-users-service)
go build -o "$tmp/fake-providers" "$repo_root/scripts/testdata/users/fake_providers.go"

service_token="synthetic-users-service-token-0123456789abcdef"
bootstrap_code="synthetic-bootstrap-code-0123456789abcdef"
oidc_client_id="fake-oidc-client"
oidc_client_secret="synthetic-oidc-secret-0123456789abcdef"
github_client_id="fake-github-client"
github_client_secret="synthetic-github-secret-0123456789abcdef"

"$tmp/fake-providers" \
  -listen 127.0.0.1:0 \
  -url-file "$tmp/fake.url" \
  -oidc-client-id "$oidc_client_id" >"$tmp/fake.log" 2>&1 &
fake_pid=$!

i=0
until [ -s "$tmp/fake.url" ]; do
  i=$((i + 1))
  [ "$i" -lt 50 ] || fail "fake providers did not start"
  sleep 0.1
done
fake_url=$(tr -d '\r\n' < "$tmp/fake.url")

http_addr="127.0.0.1:18100"
grpc_addr="127.0.0.1:19110"
svc_url="http://$http_addr"
data_dir="$tmp/users-data"
mkdir -p -m 700 "$data_dir"

start_service() {
  log_file=$1
  FORGE_USERS_TOKEN="$service_token" \
    FORGE_USERS_BOOTSTRAP_CODE="$bootstrap_code" \
    FORGE_USERS_OIDC_CLIENT_SECRET="$oidc_client_secret" \
    FORGE_USERS_GITHUB_CLIENT_SECRET="$github_client_secret" \
    "$tmp/forge-users-service" \
      --http-listen "$http_addr" \
      --grpc-listen "$grpc_addr" \
      --data-dir "$data_dir" \
      --public-url "$svc_url" \
      --allow-insecure-loopback-http=true \
      --oidc-issuer "$fake_url/oidc" \
      --oidc-client-id "$oidc_client_id" \
      --oidc-display-name "Fake OIDC" \
      --github-client-id "$github_client_id" \
      --github-display-name "Fake GitHub" \
      --github-authorize-url "$fake_url/github/login/oauth/authorize" \
      --github-token-url "$fake_url/github/login/oauth/access_token" \
      --github-api-base-url "$fake_url/github" >"$log_file" 2>&1 &
  svc_pid=$!

  i=0
  until curl -fsS "$svc_url/auth/status" >/dev/null 2>&1; do
    i=$((i + 1))
    [ "$i" -lt 50 ] || fail "forge-users-service did not start ($(cat "$log_file"))"
    sleep 0.1
  done
}

# Helper: extract a single header value (case-insensitive) from a curl -D dump.
extract_location() {
  awk 'tolower($0) ~ /^location:/ {sub(/^[^:]*:[[:space:]]*/, ""); sub(/\r$/, ""); print; exit}' "$1"
}

extract_cookie_header() {
  awk -v name="$2" 'tolower($0) ~ /^set-cookie:/ && index($0, name "=") {sub(/\r$/, ""); print}' "$1"
}

extract_cookie_value() {
  awk -v name="$2" '$6 == name {print $7; exit}' "$1"
}

# Complete an OAuth/OIDC flow and return the callback HTTP status in $cb_status,
# callback headers in $cb_headers, and cookie jar in $jar.
run_oauth_flow() {
  provider=$1
  payload=$2
  jar=$3
  cb_headers=$4

  start_headers="$tmp/start.hdr"
  start_body="$tmp/start.json"
  start_status=$(curl -sS -D "$start_headers" -c "$jar" \
    -o "$start_body" -w '%{http_code}' \
    -H "Origin: $svc_url" -H 'Content-Type: application/json' \
    -d "$payload" "$svc_url/auth/login/$provider")
  [ "$start_status" = 200 ] || fail "login start ($provider) returned $start_status: $(cat "$start_body")"

  auth_url=$(jq -er '.authUrl' "$start_body")
  auth_headers="$tmp/auth.hdr"
  auth_status=$(curl -sS -D "$auth_headers" -o /dev/null -w '%{http_code}' "$auth_url")
  [ "$auth_status" = 302 ] || fail "fake provider authorize ($provider) returned $auth_status"

  callback_url=$(extract_location "$auth_headers")
  [ -n "$callback_url" ] || fail "missing redirect Location from fake provider ($provider)"

  cb_status=$(curl -sS -D "$cb_headers" -b "$jar" -c "$jar" \
    -o "$tmp/cb.body" -w '%{http_code}' "$callback_url")
}

# 1. Start service and check unauthenticated service API rejection + initial status.
start_service "$tmp/svc1.log"

[ "$(curl -sS -o /dev/null -w '%{http_code}' "$svc_url/v1/auth/status")" = 401 ] ||
  fail "expected 401 on unauthenticated /v1/auth/status"
[ "$(curl -sS -o /dev/null -w '%{http_code}' -H 'Authorization: Bearer wrong-token' "$svc_url/v1/auth/status")" = 401 ] ||
  fail "expected 401 on invalid bearer /v1/auth/status"

curl -fsS -H "Authorization: Bearer $service_token" "$svc_url/v1/auth/status" |
  jq -e '.bootstrapRequired == true and (.providers | map(.id) | sort) == ["github", "oidc"]' >/dev/null ||
  fail "unexpected initial /v1/auth/status"

curl -fsS "$svc_url/auth/status" |
  jq -e '.authenticated == false and .bootstrapRequired == true and .bootstrapCodeRequired == true and .localAuthEnabled == true' >/dev/null ||
  fail "unexpected initial /auth/status"

if grep -Fq "$bootstrap_code" "$tmp/svc1.log"; then
  fail "configured bootstrap code must never be logged"
fi
echo "ok: initial auth status and configured bootstrap code"

# 2. Invalid bootstrap code is rejected.
[ "$(curl -sS -o /dev/null -w '%{http_code}' \
  -H "Origin: $svc_url" -H 'Content-Type: application/json' \
  -d '{"bootstrapCode":"wrong-code"}' "$svc_url/auth/login/oidc")" = 403 ] ||
  fail "expected 403 for invalid bootstrap code"

# 3. First-admin bootstrap claim via OIDC sets HttpOnly, SameSite=Lax cookie.
admin_jar="$tmp/admin.cookies"
admin_cb="$tmp/admin-cb.hdr"
run_oauth_flow oidc "$(jq -nc --arg c "$bootstrap_code" '{bootstrapCode:$c}')" "$admin_jar" "$admin_cb"
[ "$cb_status" = 303 ] || fail "expected 303 on bootstrap callback, got $cb_status: $(cat "$tmp/cb.body")"

session_hdr=$(extract_cookie_header "$admin_cb" "forge_users_session")
printf '%s\n' "$session_hdr" | grep -qi 'HttpOnly' || fail "session cookie missing HttpOnly: $session_hdr"
printf '%s\n' "$session_hdr" | grep -qi 'SameSite=Lax' || fail "session cookie missing SameSite=Lax: $session_hdr"
admin_session=$(extract_cookie_value "$admin_jar" "forge_users_session")
[ -n "$admin_session" ] || fail "missing admin session cookie value"

# 4. Bootstrap is permanently invalidated after first admin claim.
curl -fsS -b "$admin_jar" "$svc_url/auth/status" |
  jq -e '.authenticated == true and .bootstrapRequired == false and .user.role == "admin"' >/dev/null ||
  fail "expected authenticated admin with bootstrapRequired=false"

[ "$(curl -sS -o /dev/null -w '%{http_code}' \
  -H "Origin: $svc_url" -H 'Content-Type: application/json' \
  -d "$(jq -nc --arg c "$bootstrap_code" '{bootstrapCode:$c}')" \
  "$svc_url/auth/login/oidc")" = 403 ] ||
  fail "expected 403 when reusing bootstrap code after claim"
echo "ok: first-admin bootstrap claim, cookie attributes, and invalidation"

# 5. ResolveSession validates the active admin session token.
jq -nc --arg t "$admin_session" '{token:$t}' |
  curl -fsS -H "Authorization: Bearer $service_token" -H 'Content-Type: application/json' \
    -d @- "$svc_url/v1/sessions:resolve" |
  jq -e '.user.role == "admin" and .user.status == "active" and (.session.id | length > 0)' >/dev/null ||
  fail "ResolveSession did not return active admin user"
echo "ok: ResolveSession"

# 6. Closed registration rejects an unknown OIDC user without an invite or allowlist entry.
curl -fsS -X POST "$fake_url/_control/oidc" \
  -d '{"sub":"oidc-stranger-1","name":"Stranger","username":"stranger","email":"stranger@example.test"}'
stranger_jar="$tmp/stranger.cookies"
stranger_cb="$tmp/stranger-cb.hdr"
run_oauth_flow oidc '{}' "$stranger_jar" "$stranger_cb"
[ "$cb_status" = 403 ] || fail "expected 403 for closed registration, got $cb_status: $(cat "$tmp/cb.body")"
echo "ok: closed registration"

# 7. Invite onboarding via GitHub OAuth creates a member user.
invite_token=$(curl -fsS -b "$admin_jar" -H "Origin: $svc_url" -H 'Content-Type: application/json' \
  -d '{"role":"member"}' "$svc_url/auth/admin/invites" | jq -er '.token')
[ -n "$invite_token" ] || fail "expected invite token"

gh_jar="$tmp/gh.cookies"
gh_cb="$tmp/gh-cb.hdr"
run_oauth_flow github "$(jq -nc --arg c "$invite_token" '{inviteCode:$c}')" "$gh_jar" "$gh_cb"
[ "$cb_status" = 303 ] || fail "expected 303 on GitHub invite callback, got $cb_status: $(cat "$tmp/cb.body")"

gh_cookie_hdr=$(extract_cookie_header "$gh_cb" "forge_users_session")
printf '%s\n' "$gh_cookie_hdr" | grep -qi 'HttpOnly' || fail "GitHub session cookie missing HttpOnly"
printf '%s\n' "$gh_cookie_hdr" | grep -qi 'SameSite=Lax' || fail "GitHub session cookie missing SameSite=Lax"

curl -fsS -b "$gh_jar" "$svc_url/auth/status" |
  jq -e '.authenticated == true and .user.role == "member"' >/dev/null ||
  fail "expected authenticated GitHub member"
echo "ok: GitHub OAuth invite onboarding"

# 8. Allowlist onboarding via OIDC creates a member user without an invite.
curl -fsS -b "$admin_jar" -H "Origin: $svc_url" -H 'Content-Type: application/json' \
  -d '{"providerId":"oidc","subject":"oidc-allow-1","role":"member"}' \
  "$svc_url/auth/admin/allowlist" >/dev/null

curl -fsS -X POST "$fake_url/_control/oidc" \
  -d '{"sub":"oidc-allow-1","name":"Allowlisted Member","username":"allowmember","email":"allow@example.test"}'
allow_jar="$tmp/allow.cookies"
allow_cb="$tmp/allow-cb.hdr"
run_oauth_flow oidc '{}' "$allow_jar" "$allow_cb"
[ "$cb_status" = 303 ] || fail "expected 303 on allowlist OIDC callback, got $cb_status: $(cat "$tmp/cb.body")"

curl -fsS -b "$allow_jar" "$svc_url/auth/status" |
  jq -e '.authenticated == true and .user.role == "member"' >/dev/null ||
  fail "expected authenticated allowlisted member"
echo "ok: OIDC allowlist onboarding"

# 9. Admin vs member role enforcement.
[ "$(curl -sS -o /dev/null -w '%{http_code}' "$svc_url/auth/admin/users")" = 401 ] ||
  fail "expected 401 for unauthenticated /auth/admin/users"
[ "$(curl -sS -b "$gh_jar" -o /dev/null -w '%{http_code}' "$svc_url/auth/admin/users")" = 403 ] ||
  fail "expected 403 for member /auth/admin/users"
curl -fsS -b "$admin_jar" "$svc_url/auth/admin/users" |
  jq -e '(.users | length) == 3' >/dev/null ||
  fail "expected admin /auth/admin/users to list 3 users"
echo "ok: admin vs member enforcement"

# 10. Logout revokes session and expires the session cookie.
logout_hdr="$tmp/logout.hdr"
logout_status=$(curl -sS -D "$logout_hdr" -b "$admin_jar" -H "Origin: $svc_url" \
  -X POST -o /dev/null -w '%{http_code}' "$svc_url/auth/logout")
[ "$logout_status" = 204 ] || fail "expected 204 on logout, got $logout_status"
extract_cookie_header "$logout_hdr" "forge_users_session" | grep -qi 'Max-Age=0' ||
  fail "expected logout to expire session cookie"

[ "$(jq -nc --arg t "$admin_session" '{token:$t}' |
  curl -sS -o /dev/null -w '%{http_code}' \
    -H "Authorization: Bearer $service_token" -H 'Content-Type: application/json' \
    -d @- "$svc_url/v1/sessions:resolve")" = 401 ] ||
  fail "expected 401 from ResolveSession after logout"
echo "ok: logout and session revocation"

# 11. Restarting against the same data directory keeps bootstrap closed and silent.
stop_service
start_service "$tmp/svc2.log"
if grep -qi 'bootstrap code' "$tmp/svc2.log"; then
  fail "bootstrap code must not be logged after users exist"
fi
curl -fsS -H "Authorization: Bearer $service_token" "$svc_url/v1/auth/status" |
  jq -e '.bootstrapRequired == false' >/dev/null ||
  fail "expected bootstrapRequired=false after restart"
echo "ok: restart keeps bootstrap closed"
