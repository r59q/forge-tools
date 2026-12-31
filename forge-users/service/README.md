# forge-users service

Standalone microservice exposing `forge-users/library` over protobuf-defined
gRPC and REST APIs (`/v1/...`) and hardened browser HTTP authentication routes
(`/auth/...`) for Standard OIDC and GitHub OAuth2 login, session cookies,
first-admin bootstrap, logout, and admin user/invite/allowlist management.

Requires Go 1.27 and a Unix host. From this directory:

```sh
go build -o /tmp/forge-users-service ./cmd/forge-users-service
gofmt -l .
go mod tidy -diff
go vet ./...
golangci-lint run --config ../../.golangci.yml ./...
go test -race ./...
```

The module uses relative replacements for `forge-users/library`,
`forge-core/forgeapi`, and `forge-core/servicekit`; keep the repository layout.
`forge-users/service` is strictly decoupled from `forge-connector` and all
other tools.

## Run

Start with zero providers configured (useful for service-to-service checks):

```sh
openssl rand -hex 32 > service-token
chmod 600 service-token
/tmp/forge-users-service --token-file service-token --data-dir ./users-data
```

All environment variables use the `FORGE_USERS_` prefix. Flags override
environment variables. `*_ENV` flags name environment variables rather than
holding secret values; choose at most one source (`*-file` or `*-env`) per
secret.

| Flag | Environment suffix | Default |
| --- | --- | --- |
| `--http-listen` | `HTTP_LISTEN` | `127.0.0.1:8100` |
| `--grpc-listen` | `GRPC_LISTEN` | `127.0.0.1:9110` |
| `--token-file` | `TOKEN_FILE` | none |
| `--token-env` | `TOKEN_ENV` | `FORGE_USERS_TOKEN` |
| `--request-timeout` | `REQUEST_TIMEOUT` | `30s` |
| `--data-dir` | `DATA_DIR` | `./users-data` |
| `--public-url` | `PUBLIC_URL` | none |
| `--session-ttl` | `SESSION_TTL` | `24h` |
| `--invite-ttl` | `INVITE_TTL` | `24h` |
| `--flow-ttl` | `FLOW_TTL` | `10m` |
| `--cookie-name` | `COOKIE_NAME` | `forge_users_session` |
| `--cookie-secure` | `COOKIE_SECURE` | `auto` (`auto`, `true`, `false`) |
| `--bootstrap-code-file` | `BOOTSTRAP_CODE_FILE` | none |
| `--bootstrap-code-env` | `BOOTSTRAP_CODE_ENV` | `FORGE_USERS_BOOTSTRAP_CODE` |
| `--allow-insecure-loopback-http` | `ALLOW_INSECURE_LOOPBACK_HTTP` | `false` |
| `--oidc-id` | `OIDC_ID` | `oidc` (when OIDC configured) |
| `--oidc-display-name` | `OIDC_DISPLAY_NAME` | provider ID |
| `--oidc-issuer` | `OIDC_ISSUER` | none |
| `--oidc-client-id` | `OIDC_CLIENT_ID` | none |
| `--oidc-client-secret-file` | `OIDC_CLIENT_SECRET_FILE` | none |
| `--oidc-client-secret-env` | `OIDC_CLIENT_SECRET_ENV` | `FORGE_USERS_OIDC_CLIENT_SECRET` |
| `--oidc-scopes` | `OIDC_SCOPES` | `openid profile email` |
| `--oidc-client-auth-method` | `OIDC_CLIENT_AUTH_METHOD` | auto |
| `--oidc-providers-file` | `OIDC_PROVIDERS_FILE` | none |
| `--github-id` | `GITHUB_ID` | `github` (when GitHub configured) |
| `--github-display-name` | `GITHUB_DISPLAY_NAME` | `GitHub` |
| `--github-client-id` | `GITHUB_CLIENT_ID` | none |
| `--github-client-secret-file` | `GITHUB_CLIENT_SECRET_FILE` | none |
| `--github-client-secret-env` | `GITHUB_CLIENT_SECRET_ENV` | `FORGE_USERS_GITHUB_CLIENT_SECRET` |
| `--github-authorize-url` | `GITHUB_AUTHORIZE_URL` | GitHub default |
| `--github-token-url` | `GITHUB_TOKEN_URL` | GitHub default |
| `--github-api-base-url` | `GITHUB_API_BASE_URL` | GitHub default |

## First-admin bootstrap

When zero users exist in the SQLite database:

1. If `--bootstrap-code-file`, `--bootstrap-code-env`, or
   `FORGE_USERS_BOOTSTRAP_CODE` supplies a code, the service hashes it at
   startup (never logging it) and requires it during bootstrap.
2. Otherwise, first-run bootstrap is open until the initial admin account is
   created (no bootstrap code required).
3. Create the initial `admin` via `POST /auth/local/bootstrap` (username and
   password) or an external provider (`POST /auth/login/{provider}` with
   `intent: "bootstrap"` and optional `bootstrapCode`). A session cookie is set
   and bootstrap is permanently disabled.
4. Once any user exists, bootstrap is never re-activated, and registration
   stays closed by default unless an admin issues an invite or adds an
   allowlist entry.

## OIDC and GitHub app setup

Register the callback URL `<public-url>/auth/callback/<provider-id>` in each
identity provider:

- **Standard OIDC** (Keycloak, Authentik, Pocket ID, Forgejo, GitLab, Google):
  - Redirect URI: `https://app.example.com/auth/callback/oidc`
  - Grant type: Authorization Code with PKCE (`S256`)
  - Multiple OIDC providers can be configured via `--oidc-providers-file`
    pointing to a JSON array of objects with `id`, `displayName`, `issuer`,
    `clientId`, `clientSecretFile` or `clientSecretEnv`, `scopes`, and
    `clientAuthMethod`.
- **GitHub OAuth App**:
  - Authorization callback URL: `https://app.example.com/auth/callback/github`
  - Only the minimal `read:user` identity scope is requested (never repository
    scopes). Accounts map strictly on GitHub's numeric user ID.

## Service-to-service API (`/v1/...` and gRPC)

Defined in [proto/forge/users/v1/users.proto](proto/forge/users/v1/users.proto).
Every RPC requires `Authorization: Bearer <FORGE_USERS_TOKEN>` (gRPC
`authorization` metadata). REST ignores `Grpc-Metadata-*` headers, rejects
unknown JSON fields, and sets `Cache-Control: no-store` and
`X-Content-Type-Options: nosniff`.

| RPC | REST endpoint | Description |
| --- | --- | --- |
| `ResolveSession` | `POST /v1/sessions:resolve` | Validate an opaque session token; returns active user and session or `UNAUTHENTICATED`. |
| `GetAuthStatus` | `GET /v1/auth/status` | Report `bootstrapRequired` and configured login providers. |
| `ListUsers` | `GET /v1/users` | List all user accounts. |
| `GetUser` | `GET /v1/users/{user_id}` | Fetch a single user account. |
| `UpdateUserRole` | `PATCH /v1/users/{user_id}/role` | Update a user's role (`admin` or `member`). |
| `DisableUser` | `POST /v1/users/{user_id}:disable` | Disable a user and revoke active sessions. |
| `EnableUser` | `POST /v1/users/{user_id}:enable` | Re-enable a disabled user. |
| `ListUserSessions` | `GET /v1/users/{user_id}/sessions` | List active sessions for a user. |
| `RevokeSession` | `DELETE /v1/sessions/{session_id}` | Revoke a single session by ID. |
| `RevokeUserSessions` | `POST /v1/users/{user_id}/sessions:revoke` | Revoke all active sessions for a user. |
| `ListIdentities` | `GET /v1/users/{user_id}/identities` | List external identities linked to a user. |
| `GetUserByIdentity` | `POST /v1/identities:lookup` | Look up a user by `(providerId, subject)`. |
| `LinkIdentity` | `POST /v1/users/{user_id}/identities` | Link an external identity to an active user. |
| `UnlinkIdentity` | `POST /v1/users/{user_id}/identities:unlink` | Unlink an external identity (preserving at least one). |
| `CreateInvite` | `POST /v1/invites` | Create a single-use, expiring, role-scoped invite. |
| `ListInvites` | `GET /v1/invites` | List invite metadata. |
| `RevokeInvite` | `DELETE /v1/invites/{invite_id}` | Revoke an unused invite. |
| `AddAllowlistEntry` | `POST /v1/allowlist` | Pre-approve an immutable `(providerId, subject)`. |
| `ListAllowlist` | `GET /v1/allowlist` | List allowlist entries. |
| `RemoveAllowlistEntry` | `DELETE /v1/allowlist/{entry_id}` | Remove an allowlist entry. |

## Browser auth HTTP API (`/auth/...`)

Protected with `Cache-Control: no-store`, `X-Content-Type-Options: nosniff`,
1 MiB request body cap, and `http.NewCrossOriginProtection()` for
state-changing requests.

- `GET /auth/status`: returns `{authenticated, bootstrapRequired, bootstrapCodeRequired, localAuthEnabled, providers, user?}`.
- `POST /auth/local/bootstrap`: creates the initial `admin` account with local
  `{username, password, displayName?, email?, bootstrapCode?}`, sets the
  session cookie, and permanently disables bootstrap.
- `POST /auth/local/login`: authenticates `{username, password}` and sets the
  session cookie.
- `POST /auth/local/register`: redeems a single-use invite with
  `{inviteCode, username, password, displayName?, email?}` and sets the
  session cookie.
- `POST /auth/login/{provider}`: starts OIDC or GitHub OAuth2 login. Accepts
  optional `bootstrapCode`, `inviteCode`, `link: true`, and relative
  `redirectTo` in the JSON or form body (secrets in query parameters are
  rejected). Sets a short-lived `HttpOnly` flow-binding cookie (`Path=/auth/callback`)
  and returns `{authUrl, expiresAt}`.
- `GET /auth/callback/{provider}`: verifies `state` and the flow-binding cookie,
  completes provider verification and access checks, clears the flow cookie,
  sets the session cookie (`HttpOnly`, `SameSite=Lax`, and `Secure` enabled by
  default except loopback `http://` in `auto` mode), and redirects (`303`) to
  `<public-url>/<redirectTo>`. When the caller accepts `text/html` (browser
  navigation) and `--public-url` is set, callback failures redirect (`303`) to
  `<public-url>/?authError=<code>`; non-HTML callers receive a JSON error
  response.
- `POST /auth/logout`: revokes the current session and expires the session
  cookie (`Max-Age=0`).
- Self-service (authenticated session cookie required; `401` otherwise):
  - `GET /auth/me/identities`
  - `POST /auth/me/identities/unlink`
- Admin routes (active `admin` session cookie required; `401` unauthenticated,
  `403` for `member`):
  - `GET /auth/admin/users`, `GET /auth/admin/users/{userId}`
  - `PATCH /auth/admin/users/{userId}/role`,
    `POST /auth/admin/users/{userId}/disable`,
    `POST /auth/admin/users/{userId}/enable`
  - `GET /auth/admin/users/{userId}/sessions`,
    `POST /auth/admin/users/{userId}/sessions/revoke`,
    `DELETE /auth/admin/sessions/{sessionId}`
  - `GET /auth/admin/users/{userId}/identities`,
    `POST /auth/admin/users/{userId}/identities/unlink`
  - `GET /auth/admin/invites`, `POST /auth/admin/invites`,
    `DELETE /auth/admin/invites/{inviteId}`
  - `GET /auth/admin/allowlist`, `POST /auth/admin/allowlist`,
    `DELETE /auth/admin/allowlist/{entryId}`

## Docker

Build from the repository root:

```sh
docker build -f forge-users/service/Dockerfile -t forge-users-service .
docker run -p 127.0.0.1:8100:8080 -p 127.0.0.1:9110:9090 \
  -v users-data:/data -e FORGE_USERS_TOKEN forge-users-service
```

The image uses distroless static with CA certificates, runs as UID/GID
`65532:65532`, listens on `8080` (HTTP) and `9090` (gRPC), and stores the
private SQLite database in `/data` (mode `0700`).

## Regenerate protobuf code

Generated code is committed in `userspb/`. With `buf` 1.74.0 and Go installed,
run from this folder:

```sh
buf generate
go vet ./...
go test -race ./...
```

[MIT](../../LICENSE)
