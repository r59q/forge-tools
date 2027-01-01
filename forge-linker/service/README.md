# Forge-linker service

`forge-linker-service` exposes `forge-linker/library` and `forge-context`'s
persistent backlink store over authenticated gRPC and REST endpoints. It runs
standalone without upstream forge services configured, using inline mode and
manual catalogs.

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
