# forge-users

Manage local user accounts, roles, external login identity mappings, browser
sessions, first-admin bootstrap, and closed-by-default access control for
Forge-Tools deployments.

- [Library](library/): standalone Go domain model, provider interface, and
  private SQLite store for users, roles, sessions, bootstrap, invites,
  allowlists, and OAuth/OIDC authorization flow state.
- [Service](service/): standalone microservice exposing `UsersService` over
  gRPC and REST (`/v1/...`) and hardened browser OAuth/OIDC, session cookie,
  and admin HTTP routes (`/auth/...`).

## Tool boundary

- `forge-users` owns user authentication identity and access control.
- It is strictly decoupled from `forge-connector` (user login identity is
  separate from forge repository credentials) and depends on no other tool.
- Users receive immutable opaque `user_id` values matching
  `[A-Za-z0-9_-]{1,64}`, compatible with downstream services such as
  `forge-agents` and `forge-chat`.

[MIT](../LICENSE)
