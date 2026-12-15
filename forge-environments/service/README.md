# forge-environments service

Authenticated gRPC and REST API for rented compute and native forge
environments, generated from
[one protobuf definition](proto/forge/environments/v1/environments.proto).
Package `environmentspb` holds the generated bindings and package `api` exposes
`forge-environments/library/environments` and
`forge-environments/library/native` through `forge-core/servicekit`. The
service command and deployment configuration are future work.

From this directory:

```sh
buf generate
go mod tidy -diff
go build ./...
go vet ./...
go test -race ./...
```

The root Buf workspace supplies protobuf dependencies and lint rules. The
module uses relative replacements for `forge-environments/library`,
`forge-core/forgeapi` and `forge-core/servicekit`.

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
| `CreateResource` | `POST /v1/resources` | Provision a stable or on-demand rented resource. |
| `GetResource` | `GET /v1/resources/{id}` | Inspect a rented resource, live vendor state and active demos. |
| `StopResource` | `POST /v1/resources/{id}:stop` | Stop a running rented resource and close its demos. |
| `RestartResource` | `POST /v1/resources/{id}:restart` | Restart a running or stopped unexpired rented resource. |
| `DeleteResource` | `DELETE /v1/resources/{id}` | Delete a rented resource and its demos. |
| `RunWorkload` | `POST /v1/resources/{id}:runWorkload` | Run argv directly on a running, unexpired resource. |
| `CreateDemo` | `POST /v1/resources/{id}/demos` | Open a temporary demo endpoint for a port on a running resource. |
| `DeleteDemo` | `DELETE /v1/resources/{id}/demos/{demo_id}` | Close a temporary demo endpoint. |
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
stop and deletion remain available. Expiration does not promise automatic
cleanup, so callers should delete resources when finished. Vendor capabilities
may limit operations. State and observation may differ during transitions.

Workloads run argv directly on a running, unexpired resource. Environment and
stdin are workload inputs; they may contain sensitive data and must be handled
accordingly. A completed command with a nonzero exit is a successful RPC with
its exit code. Output is bounded to 1 MiB per stream with truncation flags.
A timeout or failure to execute is an RPC error, not a process exit code.

A demo forwards a selected port on a running resource. Treat its URL as a
potentially public bearer capability: anyone who obtains it may reach the
service, and the exposed application must enforce any required access control.
Close it explicitly when finished. A requested expiry cannot exceed the resource
deadline; if omitted, it inherits that deadline when present. Otherwise it has
no fixed deadline and lasts until closed or the resource is stopped or deleted.
Stopping or deleting a resource invalidates its demos; restarting does not
restore them. Expiration limits access even if cleanup is delayed.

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
