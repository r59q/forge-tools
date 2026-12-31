# forge-chat service

Serves the standalone app, forwards agent operations to forge-agents, and
persists UI metadata in one directory per deployment. Requires Go 1.27.

## Build and run

From this directory, build the app and the service:

```sh
(cd ../frontend && npm ci && npm run build)
go build -o /tmp/forge-chat-service ./cmd/forge-chat-service
go test -race ./...
```

Start forge-agents, set `FORGE_CHAT_TOKEN` to a separate browser-facing
token and set `FORGE_CHAT_AGENTS_TOKEN` to the token accepted by forge-agents.
Run `/tmp/forge-chat-service` and use the browser-facing token at
http://127.0.0.1:8097/. Both tokens support file sources and are read on use.

| Flag | Environment | Default |
| --- | --- | --- |
| `--http-listen` | `FORGE_CHAT_HTTP_LISTEN` | `127.0.0.1:8097` |
| `--grpc-listen` | `FORGE_CHAT_GRPC_LISTEN` | `127.0.0.1:9107` |
| `--assets` | `FORGE_CHAT_ASSETS` | `../frontend/dist/web` |
| `--data-dir` | `FORGE_CHAT_DATA_DIR` | `./chat-data` |
| `--agents-url` | `FORGE_CHAT_AGENTS_URL` | `http://127.0.0.1:8096` |
| `--token-file` | `FORGE_CHAT_TOKEN_FILE` | none |
| `--token-env` | `FORGE_CHAT_TOKEN_ENV` | `FORGE_CHAT_TOKEN` |
| `--agents-token-file` | `FORGE_CHAT_AGENTS_TOKEN_FILE` | none |
| `--agents-token-env` | `FORGE_CHAT_AGENTS_TOKEN_ENV` | `FORGE_CHAT_AGENTS_TOKEN` |
| `--gateway-token-file` | `FORGE_CHAT_GATEWAY_TOKEN_FILE` | none (disabled) |
| `--gateway-token-env` | `FORGE_CHAT_GATEWAY_TOKEN_ENV` | none (disabled) |
| `--request-timeout` | `FORGE_CHAT_REQUEST_TIMEOUT` | `30s` |
| `--stream-timeout` | `FORGE_CHAT_STREAM_TIMEOUT` | `11m` |

The chat token covers deployment-key chats and shared display metadata.
Account-backed turns also require the owner's subscriber credential. When
`--gateway-token-file` or `--gateway-token-env` is configured, REST and gRPC
endpoints also accept verified gateway user identity headers. See
[client setup and account turns](client-setup.md) for the operator, gateway and
subscriber settings, browser API and trusted Agents hop. Run one instance
per metadata directory. Use HTTPS when serving beyond loopback.

Build the container from the repository root with
`docker build -f forge-chat/service/Dockerfile -t forge-chat-service .`.
It serves HTTP on 8080, gRPC on 9090, and stores metadata in `/chat-data`.

## API

The same image packages the outbound worker for machines behind NAT. See the
[worker entry point, enrollment API and transport](machines.md).

### Gateway user identity

Leave both `--gateway-token-file` and `--gateway-token-env` unset to keep
gateway identity authentication disabled. Choose at most one source; the
gateway bearer is reread on each request and must differ from the chat,
forge-agents, operator and Agents delegation bearers.

When enabled, REST and gRPC routes accept requests from a trusted gateway
carrying:

- `Authorization: Bearer <gateway token>`
- `X-Forge-User-Id: <user_id>` — single nonempty value matching `[A-Za-z0-9_-]{1,64}`
- `X-Forge-User-Role: admin|member` — single lowercase value (`admin` or `member`)

Roles map to existing Forge Chat authorities:

- `admin` has operator setup, native sign-in, machine management, subscriber
  enrollment, metadata, directory, client readiness and agent access.
- `member` has metadata, directory, client readiness (shared and
  `?source=account`), invite redemption and agent access, and receives HTTP 403
  (`PERMISSION_DENIED`) on operator-only setup, machine CRUD and subscriber
  provisioning routes.

For both `admin` and `member` gateway requests, Forge Chat binds the verified
`X-Forge-User-Id` directly as `X-Forge-Subscriber` on `forge-agents` (using the
Agents delegation bearer) and paired worker hops, without requiring
`X-Forge-Subscriber-Token`, and ignores any client-supplied
`X-Forge-Subscriber-Token`. If the Agents delegation bearer is not configured,
delegated calls to `default` fail closed with HTTP 503.

Missing, malformed or duplicate gateway headers are rejected with HTTP 401
(`UNAUTHENTICATED`). Requests without the dedicated gateway bearer (including
legacy chat/operator bearers and `Grpc-Metadata-*` headers) never trust
`X-Forge-User-Id` or `X-Forge-User-Role`.

### Addressing a chat

`GET /v1/chat-machines` accepts the chat bearer, operator bearer, or a verified
gateway identity (`admin` or `member`). Its gRPC
equivalent is `MachineService.ListChatMachines`. Each entry in `machines`
has a stable `machineId`, display `name` and `state`. The built-in
`default` entry starts disabled on fresh deployments; once enabled via
`PUT /v1/machines/default`, it appears with state `configured` (which describes
configuration without probing Agents). While disabled, calls targeting `default`
return HTTP 503 with `{"code":"machine_offline"}`. Enrolled workers have 32
lowercase hex digits as their ID and appear as `connected` or `offline`. Pending
enrollments and revoked workers appear only in the operator's enrollment listing.

Use the pair `(machineId, agentId)` as the chat identity. Insert
`/chat-machines/{machineId}` after `/v1` on any agent, client setup or
metadata route below. For example, for a selected machine:

| Request | Purpose |
| --- | --- |
| `GET /v1/chat-machines/{machineId}/clients?source=account` | Check the subscriber's readiness on this machine. |
| `POST /v1/chat-machines/{machineId}/agents` | Create the chat there and keep its machine ID with the returned agent ID. |
| `GET /v1/chat-machines/{machineId}/agents/{id}/stream?after=N` | Resume this machine's transcript after sequence N. |
| `PATCH /v1/chat-machines/{machineId}/chat-metadata/{id}` | Update this chat's local display preferences. Link IDs refer to chats on the same machine. |

Worker calls return HTTP 503 with `{"code":"machine_offline"}` when the
address has no live session. Retry the same address after reconnection.
Metadata lives in Forge Chat and remains available while a worker is offline.

Unqualified calls use `default` and the existing Agents credentials.
Unqualified metadata lists only that upstream's chats. Existing files
and gRPC requests with an omitted `machine_id` continue to work.
Metadata for `default` keeps its legacy shape. Worker metadata includes
`machineId`.

### Routes

Chat and metadata routes require the chat token. Go and REST metadata clients use
[the same protobuf definition](proto/forge/chat/v1/chat.proto).

| Route | Purpose |
| --- | --- |
| `GET /` | Open the public app shell. |
| `GET /app/{file}`, `GET /src/{file}` | Load public app assets. |
| `GET /v1/chat-metadata` | List stored display preferences. |
| `PATCH /v1/chat-metadata/{id}` | Set `archived`, `links.ids`, or `islandPosition` for a chat. |

Links are outgoing chat IDs. Send `{"links":{"ids":[]}}` to clear them.
Omitted fields keep their current values. Archiving affects only the chat list.

The app also uses these
[forge-agents REST routes](../../forge-agents/service/README.md#api) through
the service. Requests use the paths, payloads and responses from forge-agents.

- `GET` and `POST /v1/agents` list and create agents.
- `GET /v1/agents/{id}` reads agent state.
- `GET /v1/agents/{id}/events` pages historical transcript events.
- `GET /v1/agents/{id}/stream?after=N` streams NDJSON after sequence `N`.
- `POST /v1/agents/{id}/messages`, `POST /v1/agents/{id}/inputs/{request}`
  and `POST /v1/agents/{id}/stop` send a turn, answer input and stop an agent.

Delete agents through the forge-agents API.
See [buf.gen.yaml](buf.gen.yaml) for the pinned generators used by `buf generate`.
