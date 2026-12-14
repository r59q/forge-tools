# forge-environments library

Manages rented compute resources (VMs or hardware) across pluggable vendor
providers through one Go broker. Import
`github.com/r59q/forge-tools/forge-environments/library/environments`.

Package `native` manages forge-owned repository environments through
forge-connector sessions. See [Native environments](#native-environments).

## Scope and boundaries

- **Rented resources vs native repository environments**: `Broker` owns rented
  compute `Resource`s (identity, lifecycle state, concurrency and expiration
  policy). Native forge repository environments (deployment targets tied to a
  repository) are distinct and live in package `native`, outside this broker.
- **Broker vs provider**: `Broker` assigns immutable broker IDs, enforces state
  transitions and policies, and persists records. A `Provider` handles VM or
  hardware operations for one vendor and returns provider-side handles.
- **Out of scope here**: concrete vendor integrations, service startup wiring
  and service transports belong in separate packages or projects. Use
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

- `WorkloadRunner` (`RunWorkload`) for running commands on a running resource.
- `DemoProvider` (`OpenDemo`, `CloseDemo`) for exposing and cleaning up
  temporary demo endpoints on a running resource.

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
