# forge-environments service contract

This module defines the agent-facing protobuf and REST API for rented compute
and native forge environments. It contains generated bindings only; handlers,
a server and deployment configuration are future work. Run `buf generate` here
and `go build ./...`, `go vet ./...` and `go test ./...` to check the module.
The root Buf workspace supplies dependencies and lint rules.

All calls require an authenticated agent authorized for the selected resource
or source and repository. Authentication and provider credentials are configured
by the service, never supplied in these messages. REST uses protobuf JSON: bytes
are base64, timestamps are RFC 3339 and durations use protobuf JSON duration
syntax. Request fields in path templates are URL-encoded path segments; encode
slashes in repository names as `%2F`. The gateway must use
`runtime.UnescapingModeAllExceptReserved` to preserve segment boundaries. Responses are the named response messages.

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
and delete; unsupported actions return UNIMPLEMENTED (HTTP 501). Callers must
not assume that stopping a native environment stops rented compute.

Errors use gRPC status codes and the gateway's standard HTTP mapping:
INVALID_ARGUMENT (400) for malformed input or deadline, UNAUTHENTICATED (401),
PERMISSION_DENIED (403), NOT_FOUND (404) for unknown resources or scopes,
ALREADY_EXISTS (409) for duplicate native names, FAILED_PRECONDITION (400) for
inactive or expired resources and invalid transitions, ABORTED (409) for
conflicting operations, UNIMPLEMENTED (501) for unsupported capabilities,
DEADLINE_EXCEEDED (504) for timeouts, and UNAVAILABLE (503) for upstream
availability failures. Other unexpected failures return INTERNAL (500). Clients
should use the status code rather than parsing error text. REST error bodies use
the standard gateway status representation.
