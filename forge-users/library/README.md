# forge-users library

Core domain model, external login providers (Standard OIDC and GitHub OAuth2),
and private SQLite store for user accounts, roles, sessions, first-admin
bootstrap, invites, allowlists, and short-lived OAuth/OIDC authorization flow
state.

Packages:

- `github.com/r59q/forge-tools/forge-users/library/users` — store, domain model,
  and `Provider` interface
- `github.com/r59q/forge-tools/forge-users/library/oidc` — Standard OIDC
  Authorization Code + PKCE provider
- `github.com/r59q/forge-tools/forge-users/library/github` — GitHub OAuth2
  provider

## Scope and boundaries

- **Pure library**: zero gRPC, protobuf, or service-layer server coupling, and
  zero dependency on `forge-connector` or any other tool.
- **Immutable identity**: every user receives an immutable opaque `user_id`
  matching `[A-Za-z0-9_-]{1,64}`. External identities map uniquely on
  `(provider_id, subject)` (never mutable usernames or emails), supporting
  OIDC `(issuer, sub)` and GitHub numeric user IDs.
- **Pluggable providers**: external login providers (such as OIDC or GitHub
  OAuth2) implement the exported `Provider` interface (`Info`, `AuthURL`,
  `Exchange`) without transport coupling.

## Security and storage invariants

- **Private SQLite**: `Open` enforces `0700` on `Config.DataDir` and `0600` on
  the database file, enables `PRAGMA foreign_keys = ON`, `WAL` journaling,
  `busy_timeout`, `synchronous = FULL`, and `STRICT` tables.
- **Hashed secrets**: session tokens, invite tokens, bootstrap codes, and
  authorization `state` values are stored only as SHA-256 digests. Sensitive
  structs redact secrets in `fmt` and `log/slog` output.
- **First-admin bootstrap**: when zero users exist, `Open` enables first-admin
  bootstrap (open by default, or gated by a pre-configured `Config.BootstrapCode`
  when set). Claiming bootstrap via local credentials or an external provider
  atomically creates the initial `admin`, issues a session, and permanently
  disables bootstrap.
- **Local credentials**: users may bootstrap, sign in, or redeem single-use
  invites with local username and password credentials hashed with
  PBKDF2-HMAC-SHA256 (per-user random salt, 600,000 iterations by default).
- **Closed by default**: after bootstrap, unrecognized external identities are
  rejected (`ErrRegistrationClosed`) unless they redeem a valid single-use
  expiring role-scoped invite or match an admin-configured allowlist entry.
- **Last-admin & last-identity guards**: demoting or disabling the last active
  `admin` fails with `ErrLastAdmin`; unlinking a user's last external identity
  fails with `ErrLastIdentity`. Disabling a user revokes all active sessions.

## Login providers

Both `oidc.Provider` and `github.Provider` implement `users.Provider` and share
safe outbound HTTP defaults: 10s request timeout, 1 MiB response body limit,
disabled HTTP redirects, secret redaction in `fmt`/`log/slog`/errors, and HTTPS
required by default (`AllowInsecureLoopbackHTTP` opts in strictly for loopback
`http://` test servers).

### Standard OIDC (`oidc`)

Configure with `oidc.New(oidc.Config{ID, Issuer, ClientID, ClientSecret, ...})`.
Compatible with Keycloak, Authentik, Pocket ID, Forgejo, GitLab, Google, and
other standard OIDC providers.

- **Discovery & JWKS**: fetches `<Issuer>/.well-known/openid-configuration`,
  validates that the discovered `issuer` matches `Config.Issuer`, caches
  discovery and JWKS metadata, and performs a cooldown-bounded JWKS refresh on
  unknown `kid` values for clean key rotation without refresh floods.
- **Authorization & token exchange**: generates `response_type=code` URLs with
  configurable scopes (default `openid profile email`), `state`, `nonce`, and
  PKCE `S256`; exchanges codes with `code_verifier` and `client_secret_basic`
  (RFC 6749 §2.3.1), `client_secret_post`, or public PKCE-only clients.
- **ID token verification**: verifies asymmetric JWS signatures (`RS256/384/512`,
  `PS256/384/512`, `ES256/384/512`, `EdDSA`) against the discovered JWKS while
  rejecting `alg: none`, symmetric algorithms, mismatched key types/curves, and
  unsupported `crit` headers. Validates `iss`, `aud` (requiring matching `azp`
  when multiple audiences exist), `exp`, `nbf`, `iat` (with `ClockSkew` leeway),
  `nonce` (constant-time), and non-empty `sub`.
- **Immutable mapping**: keys `ExternalIdentity` strictly on `(Issuer, Sub)`;
  `name`, `preferred_username`, and `email` are informational profile metadata.

### GitHub OAuth2 (`github`)

Configure with `github.New(github.Config{ClientID, ClientSecret, ...})`, with
optional `AuthorizeURL`, `TokenURL`, and `APIBaseURL` overrides for GitHub
Enterprise or local `httptest.Server` testing.

- **Minimal scope**: always requests `scope=read:user` (never repository scopes)
  with CSRF `state`.
- **Token exchange & `/user` lookup**: exchanges the callback code with
  `Accept: application/json`, rejects OAuth error payloads cleanly without
  leaking tokens or secrets, and fetches `GET /user` with the Bearer token.
- **Immutable mapping**: extracts GitHub's positive numeric `id` and normalizes
  it to a canonical decimal `Subject` string (never keying on mutable `login`
  or `email`). `name`, `login`, and `email` are non-authoritative display
  metadata.

## Public API overview

- **Store lifecycle**: `Open`, `Close`, `Providers`, `PruneExpired`
- **Bootstrap**: `BootstrapRequired`, `BootstrapCodeRequired`, `ClaimBootstrap`,
  `BootstrapLocalAdmin`
- **Local credentials**: `AuthenticateLocal`, `RegisterLocalWithInvite`,
  `HasLocalCredential`, `ValidUsername`, `NormalizeUsername`
- **Auth flows & login**: `StartAuth`, `CompleteAuth`, `AuthenticateIdentity`,
  `CreateAuthFlow`, `ConsumeAuthFlow`
- **Users & roles**: `ListUsers`, `GetUser`, `UpdateUserRole`, `DisableUser`,
  `EnableUser`
- **External identities**: `ListIdentities`, `GetUserByIdentity`,
  `LinkIdentity`, `UnlinkIdentity`
- **Sessions**: `CreateSession`, `VerifySession`, `RevokeSession`,
  `RevokeSessionByID`, `RevokeUserSessions`, `ListUserSessions`
- **Access control**: `CreateInvite`, `ListInvites`, `RevokeInvite`,
  `RedeemInvite`, `AddAllowlistEntry`, `ListAllowlist`, `RemoveAllowlistEntry`

## Build and test

Run from this directory with Go 1.27 and golangci-lint v2.15.0:

```sh
gofmt -l .
go mod tidy -diff
CGO_ENABLED=0 go build ./...
go vet ./...
golangci-lint run --config ../../.golangci.yml ./...
go test -race ./...
```

[MIT](../../LICENSE)
