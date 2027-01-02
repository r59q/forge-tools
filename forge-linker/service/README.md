# Forge-linker service

`forge-linker-service` exposes `forge-linker/library` and `forge-context`'s
persistent backlink store over authenticated gRPC and REST endpoints. It runs
standalone without upstream forge services configured, and optionally syncs
catalogs from forge services, mounted checkouts, and `forge-reactor` events.

## Configuration

Every request requires `Authorization: Bearer <token>`. Flags override
environment variables.

| Flag | Environment variable | Default | Description |
| --- | --- | --- | --- |
| `--grpc-listen` | `FORGE_LINKER_GRPC_LISTEN` | `127.0.0.1:9111` | gRPC listen address |
| `--http-listen` | `FORGE_LINKER_HTTP_LISTEN` | `127.0.0.1:8101` | REST listen address |
| `--token-file` / `--token-env` | `FORGE_LINKER_TOKEN` | — | Service bearer token |
| `--data-dir` | `FORGE_LINKER_DATA_DIR` | `./linker-data` | Private (`0700`) directory for `catalogs.db` and `context.db` |
| `--default-catalog` | `FORGE_LINKER_DEFAULT_CATALOG` | — | Optional catalog created automatically at startup |
| `--request-timeout` | `FORGE_LINKER_REQUEST_TIMEOUT` | `30s` | Per-request timeout |
| `--sync-timeout` | `FORGE_LINKER_SYNC_TIMEOUT` | `5m` | Timeout per catalog sync |
| `--sync-interval` | `FORGE_LINKER_SYNC_INTERVAL` | `0s` | Optional periodic background sync interval (`0s` disables) |
| `--sync-concurrency` | `FORGE_LINKER_SYNC_CONCURRENCY` | `2` | Maximum concurrent catalog sync runs |
| `--max-catalogs` | `FORGE_LINKER_MAX_CATALOGS` | `64` | Maximum named catalogs |

### Optional source adapters

Every upstream adapter is disabled unless its `*-addr` flag or environment
variable is set. Each gRPC upstream accepts `--<name>-addr`,
`--<name>-insecure`, `--<name>-token-file`, and `--<name>-token-env` (defaulting
to `FORGE_LINKER_<NAME>_TOKEN`):

- `repositories` (`FORGE_LINKER_REPOSITORIES_*`): repositories, branches, and tags.
- `issues` (`FORGE_LINKER_ISSUES_*`): issues (and on-demand `#N` lookup).
- `changes` (`FORGE_LINKER_CHANGES_*`): pull/merge requests (GitHub/Forgejo `#N`
  deduplication and GitLab `!N` resolution, plus on-demand lookup).
- `checkouts` (`FORGE_LINKER_CHECKOUTS_*`, `--checkouts-data-dir`,
  `--checkouts-reported-data-dir`, `--symbol-parses`): reads mounted checkouts
  read-only to index files/folders, Tree-sitter symbols (`forge-symbols`),
  Markdown heading concepts (`forge-context`), and `.evidence/` entries
  (`forge-evidence`), plus short commit SHA lookup via local `git rev-parse`.
- `code` (`FORGE_LINKER_CODE_*`): bounded on-demand full commit SHA lookup via
  `GetCommit` (never bulk-walks commit history).
- `actions` (`FORGE_LINKER_ACTIONS_*`): caches page 1 of recent pipeline runs
  and resolves older runs on demand via `GetPipeline` (never walks CI history).
- `reactor` (`FORGE_LINKER_REACTOR_*`, `--reactor-poll-interval` default `5s`):
  event-driven incremental catalog refresh on forge activity.

When `allow_on_demand_lookup: true` is set in `LinkOptions`, unresolved explicit
refs (`#N`, `!N`, commit SHAs, `pipeline #N` / `run #N`) fall back to configured
upstreams within concurrency, timeout, and positive/negative TTL cache bounds.

## API

Protobuf source of truth: [linker.proto](proto/forge/linker/v1/linker.proto).

- **Linking:** `POST /v1/link:inline`, `POST /v1/link`
- **Catalogs & sync:** `POST /v1/catalogs`, `GET /v1/catalogs`,
  `GET /v1/catalogs/{name}`, `DELETE /v1/catalogs/{name}`,
  `POST /v1/catalogs/{catalog}/targets:upsert`,
  `POST /v1/catalogs/{catalog}/targets:delete`,
  `GET /v1/catalogs/{catalog}/targets`,
  `POST /v1/catalogs/{catalog}:sync`, `GET /v1/catalogs/{catalog}/sync`
- **Link web (`forge-context`):** `POST /v1/web:forwardLinks`,
  `POST /v1/web:backlinks`, `POST /v1/web:directView`,
  `POST /v1/web:expandedView`

## Build, test, and container

Run from this directory with Go 1.27, `buf` 1.74.0, and `golangci-lint` v2.15.0:

```sh
gofmt -l .
go mod tidy -diff
CGO_ENABLED=0 go build ./...
go vet ./...
golangci-lint run --config ../../.golangci.yml ./...
go test -race ./...
```

From the repository root:

```sh
buf lint forge-linker/service/proto
buf format --diff --exit-code forge-linker/service/proto
docker build -f forge-linker/service/Dockerfile -t forge-linker-service .
```
