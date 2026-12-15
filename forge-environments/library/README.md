# forge-environments library

Manages rented compute resources (VMs or hardware) across pluggable vendor
providers through one Go broker. Import
`github.com/r59q/forge-tools/forge-environments/library/environments`.

Package `native` manages forge-owned repository environments through
forge-connector sessions. See [Native environments](#native-environments).

Package `daytona` rents on-demand Daytona sandboxes. See
[Daytona provider](#daytona-provider).

## Scope and boundaries

- **Rented resources vs native repository environments**: `Broker` owns rented
  compute `Resource`s (identity, lifecycle state, concurrency and expiration
  policy). Native forge repository environments (deployment targets tied to a
  repository) are distinct and live in package `native`, outside this broker.
- **Broker vs provider**: `Broker` assigns immutable broker IDs, enforces state
  transitions and policies, and persists records. A `Provider` handles VM or
  hardware operations for one vendor and returns provider-side handles.
- **Vendor integrations**: each lives in its own package, such as `daytona`.
  Service startup wiring and transports belong in the service. Use
  `fakeprovider` for tests and local examples.

## Segments and expiration policy

Both segments share the same `Create`, `Inspect`, `Stop`, `Restart` and
`Delete` lifecycle:

- `SegmentStable` (`stable`): explicitly managed rented resources. `ExpiresAt`
  is rejected on creation and stable resources never expire.
- `SegmentOnDemand` (`on_demand`): rented resources that accept an optional
  absolute `ExpiresAt` strictly in the future (or `nil` for no deadline).

Once an on-demand resource reaches `ExpiresAt`, `RunWorkload`, `RequestDemo`
and `Restart` are denied with `ErrExpired`. `Inspect`, `Stop` and `Delete`
remain allowed so callers or cleanup jobs can inspect and tear it down.
Inactive (`stopped` or `failed`) resources deny `RunWorkload` and `RequestDemo`
with `ErrInactive`.

## Provider contracts

Implement `Provider` for core lifecycle actions (`Capabilities`, `Create`,
`Inspect`, `Stop`, `Restart`, `Delete`), and optionally implement:

- `WorkloadRunner` (`RunWorkload`) for running commands on a running resource,
  with optional staged relative `Files` (up to `MaxWorkloadFiles` /
  `MaxWorkloadFileBytes`), optional `Background` service mode, and per-stream
  output bounded to `MaxWorkloadOutputBytes` (1 MiB) with `StdoutTruncated`
  and `StderrTruncated`.
- `DemoProvider` (`OpenDemo`, `CloseDemo`) for exposing and cleaning up
  temporary demo endpoints on a running resource. `DemoEndpoint` reports
  effective `ExpiresAt`, `Access` (such as `DemoAccessBearerLink`) and
  resource-specific `Details`, while redacting `URL` in `fmt` and `log/slog`
  output. `Stop`, `Restart` and `Delete` close tracked demos before mutating
  the resource.

`Capabilities` declares supported segments and actions. Unsupported segments or
actions fail with `ErrUnsupported` before mutating state. On partial `Create`
or `OpenDemo` failures, providers should still return any allocated handle so
the broker retains it for `CloseDemo` and `Delete` cleanup.

## Storage and concurrency

`Store.Read` returns isolated snapshots; `Store.Update` serializes concurrent
access, commits successful callbacks atomically and rolls back errors.
`MemoryStore` is included for tests and short-lived processes.

For restart recovery, use `OpenFileStore` with a private (`0700`) directory on
a local filesystem that supports advisory `flock`, atomic rename and `fsync`
(not network storage). Run one active broker process per store directory at a
time; on restart, reopen the same directory so persisted resource IDs,
deadlines, provider handles and demo handles are recovered intact. Corrupt
store files fail startup without being overwritten.

`New` recovers any interrupted transient state (`creating`, `stopping`,
`restarting`, `deleting`) as `failed` while retaining provider handles, demo
handles and expiration deadlines for cleanup. Conflicting concurrent operations
on the same resource fail immediately with `ErrConflict`.

## Automatic expiration cleanup

`Broker.ReclaimExpired` runs one synchronous cleanup pass, and `Reclaimer`
drives automatic cleanup for long-running services with controlled shutdown.

- **Selection policy**: Only `SegmentOnDemand` resources with a non-nil
  `ExpiresAt` at or before `Now` (`now >= ExpiresAt`) are selected, regardless
  of whether their state is `running`, `stopped` or `failed`. `SegmentStable`
  resources and on-demand resources without a deadline are never selected.
  Stopping and restarting a resource keeps its original deadline.
- **Cleanup timing**: A resource stays available until `now == ExpiresAt`.
  `Reclaimer.Run` runs an immediate recovery sweep on startup, then waits for
  the earliest of the next upcoming deadline, any pending `RetryInterval`
  (default `30s`) or `PollInterval` (default `1m`). Creating a new expiring
  resource wakes `Reclaimer` immediately so rentals and demo access are
  reclaimed on time even if the VM is stopped or no further requests arrive.
  Supply `Config.Now` and `ReclaimConfig.Wait` for deterministic tests.
- **Failure handling and concurrency**: Cleanup closes tracked demo handles
  (including failed demo allocations) before deleting the provider instance and
  forgetting the broker record. A provider `ErrNotFound` during demo or VM
  teardown is treated as already removed on the vendor so crash-interrupted
  deletes finish cleanly. Any other transient error leaves the record in
  `failed` state with its remaining handles preserved for retry without
  blocking other overdue resources. Failures are reported via `ReclaimReport`,
  `OnPass`, `OnError`, `LastReport` and `LastError`. Concurrent manual `Delete`
  or repeated cleanup passes serialize per resource: already-removed resources
  are listed in `AlreadyDeleted`, busy resources in `Deferred`, and neither is
  reported in `Reclaimed` or allowed to affect unrelated resources.
- **Recovery and shutdown**: After a broker restart, `New` recovers interrupted
  states and `Reclaimer.Run` immediately reclaims overdue rentals while
  scheduling surviving future deadlines. Canceling `Run`'s context stops new
  resource deletions immediately; set `ShutdownTimeout` to allow an in-flight
  deletion to drain for a bounded time before canceling it (leaving handles
  preserved as `failed`). Closing the broker also stops `Run` cleanly.

## Example

See [environments/example_test.go](environments/example_test.go) for a runnable
example using `MemoryStore` and `fakeprovider`.

```sh
go test -run '^ExampleBroker$' -v ./environments
```

## Daytona provider

`daytona.Provider` rents [Daytona](https://www.daytona.io/docs/) sandboxes
for the on-demand segment. Register it under `daytona.Vendor`:

```go
p, err := daytona.New(daytona.Config{
	APIKey:   daytona.Secret(apiKey), // injected, e.g. from daytona_api_key
	Snapshot: "my-snapshot",
})
broker, err := environments.New(ctx, environments.Config{
	Store:     store,
	Providers: map[string]environments.Provider{daytona.Vendor: p},
})
```

### Configuration

| Field | Default | Notes |
|---|---|---|
| `APIKey` | required | Sent only as a bearer header. Formats as `[REDACTED]`. |
| `APIURL` | `https://app.daytona.io/api` | https only; http for loopback tests. |
| `OrganizationID` | none | Sent as `X-Daytona-Organization-ID`. |
| `Snapshot`, `Target` | vendor default | `Spec.Image` and `Spec.Region` override them. |
| `AutoStopMinutes` | vendor default (15) | `0` disables idle auto-stop. |
| `PollInterval`, `ReadyTimeout` | `2s`, `5m` | Bound each wait for a state change. |
| `DemoTTL` | `1h` (`DefaultDemoTTL`) | Default temporary demo link lifetime (`1s`–`24h`). |
| `Now` | `time.Now().UTC()` | Optional UTC clock for deterministic tests. |

The library never reads the environment or a secret store. The service
injects the key, for example from a `daytona_api_key` secret. A missing key
or an insecure URL fails `New` with `ErrConfig`, so the vendor is never
registered. Vendor access is separate from forge-connector sessions.

### Behavior

- **Segments**: only `on_demand`. `stable`, `Spec.Profile` (sizes come from
  the snapshot) and labels under `forge-tools/`, `daytona.io/` or `daytona/`
  fail before any vendor call.
- **Identity**: the broker handle is the Daytona sandbox ID. Each sandbox is
  named `forge-<resource ID>` and labeled `forge-tools/resource-id`.
- **Create** waits until the sandbox is `started`. Sandboxes are private
  (`public: false`), never get env vars, and have auto-delete disabled so
  the broker owns deletion.
- **Stop** waits for `stopped`. **Restart** stops if needed, then starts.
  **Delete** waits until Daytona no longer finds the sandbox.
- **Workloads**: `Provider` implements `environments.WorkloadRunner` over the
  selected sandbox's Daytona toolbox API and never executes on the broker host.
  Relative `WorkloadInput.Files` are uploaded via `/files/upload` under
  `WorkDir` (or the sandbox default working directory), then `Command` runs as
  single-quoted argv inside a toolbox process session (`/process/session`).
  Stdin up to 32 KiB is forwarded; larger inputs belong in `Files`.
  - **Foreground builds and tests** (`Background: false`) return `ExitCode`
    (including nonzero exits without error), `Stdout`, `Stderr`,
    `StdoutTruncated` and `StderrTruncated`. Each stream is UTF-8 sanitized,
    redacted, and capped at 1 MiB (`MaxWorkloadOutputBytes`). The ephemeral
    session is deleted when execution finishes or is interrupted by timeout or
    cancellation (`context.DeadlineExceeded` / `context.Canceled`).
  - **Background services** (`Background: true`) start asynchronously in a
    persistent session (`runAsync: true`) and return `Background: true` with
    `ProcessID` so the service stays running in the rental while the caller
    requests a preview or runs follow-up checks. `Timeout` bounds startup only.
    Stopping or deleting the rental ends the service.
  - **Availability and secrets**: stopped, expired or deleted broker resources
    fail before any vendor call; out-of-band stopped or deleted sandboxes fail
    with `ErrInactive` or `ErrNotFound` before staging or execution. Inputs
    carrying the provider API key are rejected with `ErrInvalid`, connector
    and host environment variables are never forwarded, and provider secrets
    are redacted from outputs and errors before truncation.
- **Temporary browser demos**: `Provider` implements `environments.DemoProvider`
  via Daytona signed preview URLs
  (`/sandbox/{id}/ports/{port}/signed-preview-url` and
  `.../signed-preview-url/{token}/expire`). Sandboxes always remain private
  (`public: false`); permanent public access is never created.
  - **Who can open the link**: `DemoEndpoint.Access` is `DemoAccessBearerLink`.
    Anyone holding the returned URL can open that single port in a browser
    without Daytona or forge credentials until it expires or is revoked.
    `DemoEndpoint.Details` identifies the target `sandbox_id`, `vendor`,
    `scope` (`port`), `ttl_seconds`, `restart_behavior` (`revoked`) and
    `browser_warning` (`interstitial`).
  - **Lifetime and cleanup**: access is always temporary. Omitted demo
    expirations inherit the rental's `ExpiresAt`, or fall back to
    `Config.DemoTTL` (default `1h`) for open-ended rentals. Lifetimes are
    capped at Daytona's `24h` (`MaxDemoTTL`) signed-URL maximum and reported in
    `DemoEndpoint.ExpiresAt`. Calling `CloseDemo`, `Stop`, `Restart`, `Delete`
    or letting the rental expire and be reclaimed revokes the signed token and
    ends access.
  - **Restart behavior**: Daytona has no in-place restart. `Broker.Restart`
    revokes active demos before stopping and starting the sandbox, and
    container-class sandboxes stop running processes on stop. After restart,
    restart the service if needed and call `RequestDemo` again to obtain a
    fresh working link.
  - **Provider limitations**: Daytona signed preview URLs proxy HTTP/HTTPS
    browser traffic over HTTPS (`Protocol: "tcp"` returns `ErrUnsupported`).
    Daytona reserved internal ports (`2280` toolbox, `22222` web terminal,
    `33333` recording) are rejected with `ErrInvalid`. Daytona's hosted proxy
    shows a first-visit warning page in browsers. Services inside the sandbox
    must bind an interface reachable by the Daytona proxy, and idle
    `AutoStopMinutes` can stop the sandbox independently of demo TTL.
  - **Secrets and logs**: provider API keys and forge credentials are never
    exposed in demo links or responses. Sensitive bearer URLs and signed
    preview tokens are redacted by `fmt` and `log/slog` on `DemoEndpoint`,
    `DemoAllocation`, `DemoRecord` and `SignedPreviewURL`, and redacted from
    vendor and transport errors.
- **Recovery**: if readiness fails or times out (`ErrNotReady`), the broker
  keeps the sandbox ID as a `failed` record. If the create response is lost
  (timeout, cancellation, 5xx), the handle is the sandbox name, which
  Daytona also accepts, so `Delete` still releases an unseen sandbox. A
  clear 4xx rejection leaves no handle.
- **Errors**: vendor errors are `*daytona.APIError`; 404 wraps `ErrNotFound`,
  409 wraps `ErrConflict`, and other statuses and transport errors wrap
  `ErrProvider`. Caller timeout and cancellation stay matchable with
  `errors.Is`. The key is redacted from messages, inspection details omit the
  sandbox env, and redirects are refused.
- **Remote work and previews**: `Provider.Resolve` returns a started
  `Sandbox` with its toolbox URL. `Client.API` and `Client.Toolbox` send
  authenticated requests, for example to `/sandbox/{id}/ports/{port}/preview-url`.

### Workload and demo examples

See [daytona/example_test.go](daytona/example_test.go) for runnable examples
against local stubs (staging files, running tests, starting a background
service, and opening/closing a temporary browser demo without a public service):

```sh
go test -run '^ExampleProvider_' -v ./daytona
```

### What Daytona offers

Checked against the Daytona docs and API source (v0.190.0, the last public
release; development moved to a private codebase in June 2026).

- **Isolation**: the default class is a container on the Sysbox runtime,
  with Linux namespaces and per-sandbox vCPU, RAM and disk. It is not a
  hardware VM. A `linux-vm` class exists and comes from the snapshot, not the
  create request. Inspection reports it as `class`.
- **Lifetime**: running sandboxes auto-stop after 15 idle minutes by
  default, even with background processes. Stopped sandboxes auto-archive
  after 7 days. Auto-delete is off by default.
- **Restart**: there is no in-place restart. Stop keeps the filesystem but
  ends processes and clears memory on container runners; on VM runners stop
  pauses and keeps memory. Starting an archived sandbox restores it first and
  takes longer.

> [!WARNING]
> Default Daytona sandboxes are containers, not VMs, and stop on their own
> after 15 idle minutes. If on-demand rentals must be VMs, use a `linux-vm`
> snapshot and check `class` on inspection. Set `AutoStopMinutes` to `0` if
> the broker's expiration should be the only lifetime limit.

## Native environments

`native.Client` finds and manages named deployment environments on a
repository. Callers pass `native.Source` values holding a connector ID and a
`forgeauth.Session`; the package never sees tokens. Each call names its source
and repository, so sources never share results. No vendor configuration is
needed, and no action touches rented compute.

```go
c, err := native.New(native.Source{ID: "github", Session: session})
ref := native.Ref{
	RepositoryRef: native.RepositoryRef{Source: "github", Repository: "o/r"},
	Name:          "prod/eu",
}
env, err := c.Create(ctx, ref)
```

`List`, `Get`, `Create`, `Delete`, `Stop` and `Restart` validate input before
any request. Errors are `ErrInvalid`, `ErrUnknownSource`, `ErrUnsupported`,
`ErrExists`, `ErrNotFound` (wrapping the forge's 404) and `ErrTooLarge`.
Other forge failures are `*forgehttp.Error` values. `Sources` reports each
source's `Capabilities`.

Names are escaped, so `prod/eu` is sent as `prod%2Feu`. GitHub matches names
case-insensitively. `Create` looks the name up first and returns `ErrExists`
rather than changing an existing environment; GitHub's API creates or
updates, so a concurrent create can still race.

### Support matrix

| Action | GitHub | GitLab | Forgejo |
|---|---|---|---|
| List, Get | yes | not yet | no API |
| Create, Delete | yes | not yet | no API |
| Stop | no API | not yet | no API |
| Restart | no API | no API | no API |

- **GitHub**: repository environments API. It has no environment stop or
  restart, so both return `ErrUnsupported`.
- **GitLab**: has an environments API with numeric IDs, a native stop, and
  delete only after stop. Not implemented yet; all actions return
  `ErrUnsupported`.
- **Forgejo**: has no repository environments API; all actions return
  `ErrUnsupported`.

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
