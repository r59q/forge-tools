# forge-users library

Core domain model, external login provider interface, and private SQLite store
for user accounts, roles, sessions, first-admin bootstrap, invites, allowlists,
and short-lived OAuth/OIDC authorization flow state.

Import `github.com/r59q/forge-tools/forge-users/library/users`.

## Scope and boundaries

- **Pure library**: zero gRPC, protobuf, or HTTP transport imports, and zero
  dependency on `forge-connector` or any other tool.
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
- **First-admin bootstrap**: when zero users exist, `Open` hashes a
  pre-configured `Config.BootstrapCode` or generates a high-entropy one-time
  code exposed once via `TakeBootstrapCode`. Claiming bootstrap validates the
  code in constant time and atomically creates the initial `admin`, links its
  external identity, issues a session, and permanently disables bootstrap.
- **Closed by default**: after bootstrap, unrecognized external identities are
  rejected (`ErrRegistrationClosed`) unless they redeem a valid single-use
  expiring role-scoped invite or match an admin-configured allowlist entry.
- **Last-admin & last-identity guards**: demoting or disabling the last active
  `admin` fails with `ErrLastAdmin`; unlinking a user's last external identity
  fails with `ErrLastIdentity`. Disabling a user revokes all active sessions.

## Public API overview

- **Store lifecycle**: `Open`, `Close`, `Providers`, `PruneExpired`
- **Bootstrap**: `TakeBootstrapCode`, `BootstrapRequired`, `ClaimBootstrap`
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
