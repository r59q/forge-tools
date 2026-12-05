# Machine enrollment

Forge Chat serves the REST API below and the equivalent gRPC
[MachineService](proto/forge/chat/v1/machines.proto). SinterGuild exposes
the four operator operations under `/api/setup`. The worker exchanges its
code directly with Forge Chat over HTTPS (or loopback for local testing).

| Caller | Method and Forge Chat path | Request | Success response |
| --- | --- | --- | --- |
| Operator | `POST /v1/machines` | `{"name":"Build worker"}` | `machineId`, `enrollmentCode`, `expiresAt` |
| Operator | `GET /v1/machines` | Empty | `{"machines":[{"machineId":"…","name":"Build worker","state":"waiting"}]}` |
| Operator | `POST /v1/machines/{machineId}/retry` | Empty | Fresh enrollment with the same `machineId` |
| Operator | `DELETE /v1/machines/{machineId}` | Empty | `{}` |
| Worker | `POST /v1/machine-enrollments/exchange` | `{"enrollmentCode":"…"}` | `{"machineId":"…","machineToken":"…"}` |

Send the [management operator bearer](client-setup.md#browser-authorization)
in the Authorization header. Each creation allocates a unique stable ID.
The display name accepts 1–80 characters after trimming, excludes control
characters and may be reused. Save the ID to retry or revoke a specific machine.

Deliver the enrollment code privately to the worker. It expires in ten minutes
(`expiresAt` is UTC) and succeeds once. The worker needs only this code. Save the
returned ID and token in private durable storage for reconnects. Send secrets
in JSON bodies and omit query parameters. Responses use `Cache-Control: no-store`.

| State | Meaning and operator action |
| --- | --- |
| `waiting` | The current code is redeemable. Retry replaces it immediately. |
| `expired` | The code timed out. Retry issues a new one. |
| `offline` | A credential was issued and no live connection is observed. If the exchange response was lost, retry invalidates that credential and issues a new code. |
| `connected` | The transport registered an authenticated session. Revoke to stop it. |
| `revoked` | The identity is retired. Create a new identity for a replacement. |

Invalid or consumed codes and invalid management bearers return HTTP 401.
Unknown IDs and ineligible retries return HTTP 400. Revoking a retired ID
succeeds again. Status listings include retired machines and omit all credentials.

## Transport integration

Use one `machines.Registry` per running Chat instance and retain `machines.db`
in the configured Chat data directory. It stores only credential digests.
`Verify(ctx, id, token)` checks the claimed identity without changing status.
When a transport session is established, call `Connect(ctx, id, token)`. It
rechecks the credential and returns a connection handle. Stop serving the
session when `Done()` closes, and call `Close()` on disconnect. Revocation,
replacement by a new connection, and registry shutdown signal the handle.
After a restart, enrolled workers appear offline until they reconnect.

The [chat directory and addressing API](README.md#addressing-a-chat) uses
these stable IDs. Bind `web.AgentProxy.Dispatch` to the authenticated session
for the supplied ID. It receives a relative Agents request with a cancellable
context and returns an HTTP response whose body may stream. Return
`web.ErrMachineOffline` if that session is absent. The service currently
ships without an outbound worker transport, so enrolled workers stay offline
until one is integrated. The configured Agents upstream works independently.

## Checkout access handoff

The generated setup uses the one-time enrollment code to bootstrap checkout
access. The pairing coordinator retains the connection IDs approved by the
operator and uses the stable machine ID to call
[management provisioning](../../forge-tools-management/service/README.md#machine-checkout-access)
after validating enrollment. The worker supplies only its enrollment proof.

The enrollment transport must relay the returned proxy origin and scoped token
in the successful private exchange response. The bootstrap writes the token
to a file with mode `0600`, readable by the local Checkouts service account.
Mount it read-only and set `FORGE_CHECKOUTS_CONNECTOR_TOKEN_FILE` to its path
and `FORGE_CHECKOUTS_CONNECTOR_URL` to the proxy origin. Keep the token out of
the generated Compose text, URLs, command arguments and logs. Preserve the
private file across restarts. On re-enrollment replace it with the newly issued
token.

The current exchange returns the machine identity and transport credential.
The checkout grant can be exercised independently through management using a
synthetic machine ID until the bootstrap consumes the additional configuration.
