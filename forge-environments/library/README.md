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
- **Out of scope here**: concrete vendor integrations, automatic background
  cleanup and service transports belong in separate packages or projects. Use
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
`MemoryStore` is included for tests and short-lived processes; supply a durable
`Store` for restart recovery.

`New` recovers any interrupted transient state (`creating`, `stopping`,
`restarting`, `deleting`) as `failed` while retaining provider and demo handles
for cleanup. Conflicting concurrent operations on the same resource fail
immediately with `ErrConflict`.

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
