# forge-environments service

Authenticated gRPC and REST service for rented compute and native forge
environments, generated from
[one protobuf definition](proto/forge/environments/v1/environments.proto).
Requires Go 1.27 and a Unix host. From this directory:

```sh
go build -o /tmp/forge-environments-service ./cmd/forge-environments-service
gofmt -l .
go mod tidy -diff
go vet ./...
go test -race ./...
```

The module uses relative replacements for `forge-environments/library`,
`forge-connector/library`, `forge-core/forgeapi` and `forge-core/servicekit`;
keep the repository layout. Tests use fake Daytona and GitHub upstreams with a
real connector proxy; no real secrets or vendor rentals are needed.

## Run

Start in safe mode (no rental vendor, no connector; useful for auth, transport
and non-vendor checks):

```sh
openssl rand -hex 32 > service-token
chmod 600 service-token
/tmp/forge-environments-service --token-file service-token --data-dir ./environments-data
```

In safe mode, both authenticated transports start, native environment calls
return `NOT_FOUND` until a connector is configured, and rented resource calls
return `NOT_FOUND` until a vendor is enabled.

Enable native repository environments through `forge-connector` by supplying
`--connector-url http://127.0.0.1:8081` and `--connector-token-file connector-token`.
The connector supplies authenticated forge sessions on every native RPC, so this
service never handles forge tokens.

Enable the Daytona rental provider with `--vendor daytona` and an operator-supplied
API key from a secret file or environment variable (for example a mounted
`daytona_api_key` file or a named variable):

```sh
/tmp/forge-environments-service \
  --token-file service-token \
  --data-dir ./environments-data \
  --vendor daytona \
  --daytona-api-key-file /run/secrets/daytona_api_key
```

The service never reads Vault directly and never accepts raw credentials as CLI
flags. Supplying `--vendor daytona` without a readable API key, or passing
`--daytona-*` flags without `--vendor daytona`, fails startup cleanly without
echoing secret values.

All environment names below have the prefix `FORGE_ENVIRONMENTS_`. Flags
override environment values. Token and key `*_ENV` settings name environment
variables, not secret values; choose one source (`*-file` or `*-env`) per
secret. Service and connector tokens are reread on each request for rotation;
the Daytona API key is read at startup.

| Flag                         | Environment suffix         | Default                                       |
| ---------------------------- | -------------------------- | --------------------------------------------- |
| `--data-dir`                 | `DATA_DIR`                 | `./environments-data`                         |
| `--http-listen`              | `HTTP_LISTEN`              | `127.0.0.1:8099`                              |
| `--grpc-listen`              | `GRPC_LISTEN`              | `127.0.0.1:9109`                              |
| `--token-file`               | `TOKEN_FILE`               | none                                          |
| `--token-env`                | `TOKEN_ENV`                | variable `FORGE_ENVIRONMENTS_TOKEN`           |
| `--connector-url`            | `CONNECTOR_URL`            | none (native sources disabled)                |
| `--connector-token-file`     | `CONNECTOR_TOKEN_FILE`     | none                                          |
| `--connector-token-env`      | `CONNECTOR_TOKEN_ENV`      | variable `FORGE_ENVIRONMENTS_CONNECTOR_TOKEN` |
| `--request-timeout`          | `REQUEST_TIMEOUT`          | `5m`                                          |
| `--vendor`                   | `VENDOR`                   | none (safe mode); supported: `daytona`        |
| `--daytona-api-key-file`     | `DAYTONA_API_KEY_FILE`     | none                                          |
| `--daytona-api-key-env`      | `DAYTONA_API_KEY_ENV`      | variable `FORGE_ENVIRONMENTS_DAYTONA_API_KEY` |
| `--daytona-api-url`          | `DAYTONA_API_URL`          | `https://app.daytona.io/api`                  |
| `--daytona-org-id`           | `DAYTONA_ORG_ID`           | none                                          |
| `--daytona-snapshot`         | `DAYTONA_SNAPSHOT`         | vendor default                                |
| `--daytona-target`           | `DAYTONA_TARGET`           | vendor default                                |
| `--daytona-auto-stop-minutes`| `DAYTONA_AUTO_STOP_MINUTES`| vendor default (`15`); `0` disables auto-stop |
| `--daytona-poll-interval`    | `DAYTONA_POLL_INTERVAL`    | `2s`                                          |
| `--daytona-ready-timeout`    | `DAYTONA_READY_TIMEOUT`    | `5m`                                          |
| `--daytona-demo-ttl`         | `DAYTONA_DEMO_TTL`         | `1h` (`1s` to `24h`)                          |
| `--reclaim-poll-interval`    | `RECLAIM_POLL_INTERVAL`    | `1m`                                          |
| `--reclaim-retry-interval`   | `RECLAIM_RETRY_INTERVAL`   | `30s`                                         |
| `--reclaim-shutdown-timeout` | `RECLAIM_SHUTDOWN_TIMEOUT` | `5s`                                          |

## Persistent state and expiration cleanup

The data directory (`--data-dir`, `/data` in the container) holds
`environments.json` and `store.lock`. Metadata updates use private files, fsync
and atomic rename on a local filesystem supporting `flock`; run one service
instance per directory. Keep the directory private.

On startup, the broker recovers any interrupted transient states as `failed`
while retaining provider handles, demo handles and expiration deadlines. The
background expiration reclaimer immediately sweeps overdue on-demand resources,
then wakes as future deadlines arrive. Failed cleanups retain their handles and
retry on `--reclaim-retry-interval`. On `SIGINT`/`SIGTERM`, the HTTP/gRPC
servers drain for up to five seconds and any in-flight cleanup drains for up to
`--reclaim-shutdown-timeout` before exiting cleanly without starting new
deletions.

## Authentication

Every request requires `Authorization: Bearer <service token>` (gRPC
`authorization` metadata for gRPC). Authentication runs before any provider,
source or forge side effect. REST ignores `Grpc-Metadata-*` headers, rejects
multiple `Authorization` headers, rejects unknown JSON fields and sets
`Cache-Control: no-store` and `X-Content-Type-Options: nosniff`. Provider and
forge credentials are configured by the service, never supplied in requests.

## Public endpoints

REST uses protobuf JSON: bytes are base64, timestamps are RFC 3339 and
durations use protobuf JSON duration syntax. Path parameters are URL-encoded
segments; encode slashes in repository paths and native environment names as
`%2F`. The REST handler enables `runtime.UnescapingModeAllExceptReserved` to
preserve segment boundaries. Responses are the named response messages.

| RPC | REST endpoint | Description |
| --- | --- | --- |
| `ListResources` | `GET /v1/resources` | List all tracked rented resources in creation order. |
| `CreateResource` | `POST /v1/resources` | Provision a stable or on-demand rented resource. |
| `GetResource` | `GET /v1/resources/{id}` | Inspect a rented resource, live vendor state and active demos. |
| `StopResource` | `POST /v1/resources/{id}:stop` | Stop a running rented resource and close its demos. |
| `RestartResource` | `POST /v1/resources/{id}:restart` | Restart a running or stopped unexpired rented resource. |
| `DeleteResource` | `DELETE /v1/resources/{id}` | Delete a rented resource and its demos. |
| `RunWorkload` | `POST /v1/resources/{id}:runWorkload` | Stage optional files and run argv (foreground or background) on a running resource. |
| `CreateDemo` | `POST /v1/resources/{id}/demos` | Open a temporary demo endpoint for a port on a running resource. |
| `DeleteDemo` | `DELETE /v1/resources/{id}/demos/{demo_id}` | Close a temporary demo endpoint. |
| `ListNativeSources` | `GET /v1/sources` | List configured connector sources and native capabilities. |
| `ListNativeEnvironments` | `GET /v1/sources/{source}/repositories/{repository}/environments` | Discover forge-owned repository environments. |
| `CreateNativeEnvironment` | `POST /v1/sources/{source}/repositories/{repository}/environments` | Create a forge-owned repository environment. |
| `GetNativeEnvironment` | `GET /v1/sources/{source}/repositories/{repository}/environments/{name}` | Look up a forge-owned repository environment. |
| `DeleteNativeEnvironment` | `DELETE /v1/sources/{source}/repositories/{repository}/environments/{name}` | Delete a forge-owned repository environment. |
| `StopNativeEnvironment` | `POST /v1/sources/{source}/repositories/{repository}/environments/{name}:stop` | Stop a native environment when supported by the forge. |
| `RestartNativeEnvironment` | `POST /v1/sources/{source}/repositories/{repository}/environments/{name}:restart` | Restart a native environment when supported by the forge. |

## Semantics

Rented resources are selected by vendor and opaque resource ID. Stable and
on-demand resources share create, inspect, stop, restart and delete operations.
Stable resources have no expiration; on-demand expiration is optional. When a
deadline is reached, new workloads, demos and restarts are rejected; inspection,
stop and deletion remain available. The service reclaims expired on-demand
resources automatically (and resumes cleanup after restarts), while callers
should still delete resources explicitly when finished. Vendor capabilities
may limit operations. State and observation may differ during transitions.

Workloads run argv directly on a running, unexpired resource and may stage
relative `files` (base64 in REST JSON) under `work_dir` before running.
Environment, staged files and stdin are workload inputs; they may contain
sensitive data and must be handled accordingly. Setting `background: true`
starts a long-lived service inside the rental and returns `background: true`
with an opaque `process_id` so the service stays running for a demo endpoint;
`timeout` then bounds startup only. A completed foreground command with a
nonzero exit is a successful RPC with its exit code. Output is bounded to 1 MiB
per stream with truncation flags. A timeout or failure to execute is an RPC
error, not a process exit code.

A demo forwards a selected port on a running resource and reports its `access`
model (such as `bearer_link`) and provider `details`. Treat its URL as a
potentially public bearer capability: anyone who obtains it may reach the
service, and the exposed application must enforce any required access control.
Close it explicitly when finished. A requested expiry cannot exceed the resource
deadline; if omitted, it inherits that deadline when present, and providers may
apply their own default or maximum temporary lifetime (such as Daytona's
`--daytona-demo-ttl`, capped at 24 hours). Stopping or deleting a resource
invalidates its demos; restarting does not restore them. Expiration limits
access even if cleanup is delayed.

Native environments are forge-owned deployment targets, scoped by connector
source and repository and identified by name. They are separate from rented
resources. Native stop and restart depend on forge capabilities, as may create
and delete; unsupported actions return `UNIMPLEMENTED` (HTTP 501). Callers must
not assume that stopping a native environment stops rented compute.

## Errors

Errors return bare gRPC status codes and standard gateway HTTP status JSON; raw
upstream errors, input payloads and credentials are never echoed:

- `INVALID_ARGUMENT` (400): malformed input, deadline, port or unknown JSON field.
- `UNAUTHENTICATED` (401): missing, duplicate or invalid bearer token.
- `PERMISSION_DENIED` (403): forge denied access.
- `NOT_FOUND` (404): unknown resource, demo, vendor, source or native environment.
- `ALREADY_EXISTS` (409): duplicate native environment name.
- `FAILED_PRECONDITION` (400): inactive or expired resource, or invalid state transition.
- `ABORTED` (409): conflicting operation in progress.
- `UNIMPLEMENTED` (501): unsupported vendor or forge capability.
- `DEADLINE_EXCEEDED` (504): request or workload timeout.
- `UNAVAILABLE` (503): upstream provider, source loader or forge availability failure.
- `INTERNAL` (500): other unexpected failures.

REST and gRPC request bodies are capped at 1 MiB. Listeners use plaintext;
terminate TLS at a reverse proxy or gateway for remote access.

## Docker

Build from the repository root:

```sh
docker build -f forge-environments/service/Dockerfile -t forge-environments-service .
docker run -p 127.0.0.1:8099:8080 -p 127.0.0.1:9109:9090 \
  -v environments-data:/data -e FORGE_ENVIRONMENTS_TOKEN forge-environments-service
```

The image uses distroless static with CA certificates, runs as UID 65532,
listens on 8080 (REST) and 9090 (gRPC) and stores metadata in `/data`. Mount
operator secret files read-only (for example `-v ./daytona_api_key:/run/secrets/daytona_api_key:ro`
with `FORGE_ENVIRONMENTS_VENDOR=daytona` and
`FORGE_ENVIRONMENTS_DAYTONA_API_KEY_FILE=/run/secrets/daytona_api_key`).

## Regenerate

Generated files are committed in `environmentspb/`. To regenerate, install
[buf](https://buf.build/docs/installation) 1.74.0 and Go, then run from this
folder:

```sh
buf generate
go vet ./...
go test ./...
```

CI fails when the generated code is out of date.
