# Machine enrollment

Forge Chat serves the REST API below and the equivalent gRPC
[MachineService](proto/forge/chat/v1/machines.proto). SinterGuild exposes
the operator operations under `/api/setup` and the two worker operations
under `/api/worker`. Use HTTPS, or HTTP on loopback for local testing.

| Caller | Method and Forge Chat path | Request | Success response |
| --- | --- | --- | --- |
| Operator | `PUT /v1/machines/default` | `{"name":"Built-in server"}` (optional) | `{"machineId":"default","name":"Built-in server","state":"configured"}` |
| Operator | `POST /v1/machines` | `{"name":"Build worker","connectionIds":["approved-id"]}` | `machineId`, `enrollmentCode`, `expiresAt` |
| Operator | `GET /v1/machines` | Empty | `{"machines":[{"machineId":"…","name":"Build worker","state":"waiting","connectionIds":["approved-id"]}]}` |
| Operator | `POST /v1/machines/{machineId}/retry` | Empty | Fresh enrollment with the same `machineId` |
| Operator | `DELETE /v1/machines/{machineId}` | Empty | `{}` (removes `default` when `machineId` is `default`, or revokes a paired worker) |
| Worker | `POST /v1/machine-enrollments/exchange` | `{"enrollmentCode":"…","machineId":"…"}`, with optional expected ID | `machineId`, `machineToken`, and for scoped workers `checkoutProxyUrl` and `checkoutToken` |
| Worker | `GET /v1/machines/{machineId}/connect` | WebSocket upgrade with machine bearer | HTTP 101, subprotocol `forge-agents-h2-v1` |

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
| `configured` | The built-in server (`default`) is enabled. Remove (`DELETE /v1/machines/default`) to disable it. |
| `waiting` | The current code is redeemable. Retry replaces it immediately. |
| `expired` | The code timed out. Retry issues a new one. |
| `offline` | A credential was issued and no live connection is observed. If the exchange response was lost, retry invalidates that credential and issues a new code. |
| `connected` | The transport registered an authenticated session. Revoke to stop it. |
| `revoked` | The identity is retired. Create a new identity for a replacement. |

Invalid or consumed codes and invalid management bearers return HTTP 401.
Unknown IDs and ineligible retries return HTTP 400. A failed grant update
returns HTTP 503. Revoking a retired ID succeeds again when its grant is
absent. Status listings include retired machines and omit credentials.

## Worker invocation

The Forge Chat service image includes `/usr/local/bin/forge-chat-worker`.
Start with the [generated SinterGuild setup](../../sinterguild/app/README.md#add-a-machine)
for a fresh machine.
For a native build, run `go build ./cmd/forge-chat-worker` from this project.
Point the worker at the public SinterGuild origin and its own local Agents
service. Each flag also accepts the corresponding environment variable.

| Flag | Environment | Default |
| --- | --- | --- |
| `-gateway-url` | `FORGE_WORKER_GATEWAY_URL` | Required HTTPS origin |
| `-agents-url` | `FORGE_WORKER_AGENTS_URL` | `http://agents:8080` |
| `-data-dir` | `FORGE_WORKER_DATA_DIR` | `/worker-data` |
| `-agents-token-file` | `FORGE_WORKER_AGENTS_TOKEN_FILE` | `/run/secrets/agents-token` |
| `-delegation-token-file` | `FORGE_WORKER_DELEGATION_TOKEN_FILE` | Optional for shared chats, required for client setup and subscriber requests |
| `-machine-id` | `FORGE_WORKER_MACHINE_ID` | Optional expected identity, required with `-replace` |
| `-local-auth-dir` | `FORGE_WORKER_LOCAL_AUTH_DIR` | Optional private directory for generated local bearers |
| `-connector-auth-dir` | `FORGE_WORKER_CONNECTOR_AUTH_DIR` | Optional private grant directory, set together with local auth |

Set the Compose service's entry point to the worker binary. Mount a separate
named volume at `/worker-data` on each machine. The image prepares this
directory with mode `0700` for UID/GID `65532:65532`. Share the local
bearer files only with this machine's Agents service. Configure Agents with
`FORGE_AGENTS_TOKEN_FILE` and `FORGE_AGENTS_DELEGATION_TOKEN_FILE` respectively.
Generate distinct tokens for each role on each machine.

Pair once using Bash in a private terminal with shell tracing disabled.
The code goes through standard input.

```bash
read -rsp 'Enrollment code: ' code && echo
printf '%s\n' "$code" | docker compose run --rm --no-deps -T worker -enroll
unset code
docker compose up -d
```

Enrollment atomically saves the ID, reconnect token and gateway origin in
`identity.json` (mode `0600`). Both startup and repeated `-enroll` invocations
reuse this file. Keep the volume private across container recreation.
For an operator retry, run `-enroll -replace` with the expected machine ID
and restart the worker with the same volumes. Revoke a lost machine from
the central operator UI.

## Connection protocol

The worker opens a TLS WebSocket to
`/api/worker/v1/machines/{machineId}/connect` with its durable token in
`Authorization: Bearer …`. SinterGuild strips the worker prefix. Chat
authenticates the ID and token, negotiates `forge-agents-h2-v1`, then sends
the HTTP/2 client preface. Binary WebSocket messages carry the ordered
HTTP/2 byte stream. The worker serves HTTP/2 on this connection and
forwards the [chat and client operations](README.md#addressing-a-chat) to
its fixed local Agents origin.

Each HTTP/2 stream carries one request and response. DATA frames carry
incremental transcript bytes, and stream resets propagate cancellation.
The local hop uses a worker-specific service bearer for shared requests
and a worker-specific delegation bearer for verified operator or subscriber
assertions. Browser proofs, central bearers and upstream private headers
stay at their respective boundaries.

The gateway registers a session after an HTTP/2 PING succeeds. Idle peers
exchange PINGs after 25 seconds and time out after another 10 seconds.
The worker reconnects with backoff up to 30 seconds. An authenticated
replacement or revocation closes the old connection, including active calls.
A mid-response disconnect interrupts the body. The caller can resume a
transcript from its last complete sequence. New calls to an offline worker
return HTTP 503 with `{"code":"machine_offline"}`. Calls are never replayed
on another connection.

Run one Chat instance per persistent Chat data directory. Its
`machines.db` holds credential digests. Live routes are rebuilt as workers
reconnect after a gateway restart.

## Checkout access handoff

Set `FORGE_CHAT_CHECKOUT_MANAGEMENT_URL` to the internal Management REST
base URL. Chat uses the bearer from `FORGE_CHAT_OPERATOR_TOKEN_FILE` to call
[management provisioning](../../forge-tools-management/service/README.md#machine-checkout-access)
for the connection IDs saved at creation. Omit `connectionIds` to pair
without Connector access. Chat provisions a fresh fetch-only grant after
checking the enrollment code. Retry withdraws the previous grant and
preserves the approved scope. Revocation withdraws the grant before retiring
the identity and disconnecting its transport. Retry the operator action
if Management is unavailable.

The worker receives the grant in the private exchange response. In the
generated setup, enrollment writes the proxy origin and token into the
private Connector volume, mounted read-only by Checkouts. The token file
has mode `0600`. The worker reconnect credential lives in its own volume.
Keep both volumes private across container recreation.

Both `GET /v1/machines` and `GET /v1/chat-machines` report each paired
machine's approved `connectionIds`. When creating a checkout chat on a paired
machine fails with HTTP 400 or 404 and the machine lacks access to the
requested connection, Forge Chat strips the upstream body as usual and returns
`{"code":"checkout_not_configured"}` or `{"code":"checkout_connection_denied"}`.
