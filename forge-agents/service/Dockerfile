# syntax=docker/dockerfile:1
# Build from the repository root:
#   docker build -f forge-agents/service/Dockerfile -t forge-agents-service .

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:d200d2dd76b03a99b52651fd1325aff7dcd35422c35c01bac56571b0507f3deb AS build
WORKDIR /src
COPY forge-core/forgeapi/go.mod forge-core/forgeapi/
COPY forge-core/servicekit/go.mod forge-core/servicekit/go.sum forge-core/servicekit/
COPY forge-connector/library/go.mod forge-connector/library/go.sum forge-connector/library/
COPY forge-checkouts/library/go.mod forge-checkouts/library/
COPY forge-checkouts/service/go.mod forge-checkouts/service/go.sum forge-checkouts/service/
COPY forge-agents/library/go.mod forge-agents/library/
COPY forge-agents/service/go.mod forge-agents/service/go.sum forge-agents/service/
WORKDIR /src/forge-agents/service
RUN --mount=type=cache,target=/go/pkg/mod go mod download
WORKDIR /src
COPY forge-core/forgeapi/ forge-core/forgeapi/
COPY forge-core/servicekit/ forge-core/servicekit/
COPY forge-connector/library/ forge-connector/library/
COPY forge-checkouts/library/ forge-checkouts/library/
COPY forge-checkouts/service/ forge-checkouts/service/
COPY forge-agents/library/ forge-agents/library/
COPY forge-agents/service/ forge-agents/service/
WORKDIR /src/forge-agents/service
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/forge-agents-service ./cmd/forge-agents-service

# The three agent CLIs are Node packages, pinned so an image rebuild never
# changes the event formats the adapters parse. Use glibc Debian slim because
# Google Antigravity CLI releases require glibc.
FROM node:24-bookworm-slim@sha256:57701ab7c5e907b8a28c043c4ae5dad66156fc2016bc05602f07d688cf2c0202
RUN apt-get update && \
    apt-get install -y --no-install-recommends git ca-certificates ripgrep curl && \
    rm -rf /var/lib/apt/lists/* && \
    npm install -g --no-fund --no-audit \
      @anthropic-ai/claude-code@2.1.326 \
      @openai/codex@0.169.0 \
      @google/gemini-cli@0.68.0 && \
    npm cache clean --force && \
    groupadd -g 65532 agent && useradd -u 65532 -g 65532 -m -d /home/agent -s /bin/sh agent
# Pin the release URL and manifest hash for each architecture so a rebuild
# cannot pick up a newer Antigravity CLI unexpectedly.
ARG TARGETARCH
RUN set -eu; \
    release=1.6.7-6098544143237120; \
    case "$TARGETARCH" in \
      amd64) asset=linux-x64/cli_linux_x64.tar.gz; \
             sha512=2de21550d8eebf98b21e7c5bbb430dadece3dc66a1ae021cab3feeab2fe42b76fc5729f446f4d7158f645225034b78465dcbdbcda4b7cab20500744de58fba6b ;; \
      arm64) asset=linux-arm/cli_linux_arm64.tar.gz; \
             sha512=07912ba513449f8804faf28dccf258482a104121f1c661f517f61dba1518533abcccef3451ef7b0463648a7260745ef2f088964a1c2de82d9727aacbab57eddd ;; \
      *) echo "Antigravity CLI is unavailable for linux/$TARGETARCH" >&2; exit 1 ;; \
    esac; \
    staging=$(mktemp -d); \
    trap 'rm -rf "$staging"' EXIT; \
    curl -fsSL -o "$staging/agy.tar.gz" "https://storage.googleapis.com/antigravity-public/antigravity-cli/$release/$asset"; \
    printf '%s  %s\n' "$sha512" "$staging/agy.tar.gz" | sha512sum -c -; \
    tar -xzf "$staging/agy.tar.gz" -C "$staging" antigravity; \
    install -m 0755 "$staging/antigravity" /usr/local/bin/agy
# Create a searchable directory before COPY applies the settings file's mode.
# Set /agents-data to 0700 before Docker uses it to initialize fresh volumes.
RUN install -d -m 0755 -o 0 -g 0 /etc/forge-agents && \
    install -d -m 0700 -o 65532 -g 65532 /agents-data
COPY --from=build /out/forge-agents-service /usr/local/bin/forge-agents-service
COPY --chown=0:0 --chmod=0644 forge-agents/service/gemini-settings.json /etc/forge-agents/gemini.json
VOLUME ["/agents-data"]
# Client processes receive their own private HOME under the data volume.
ENV HOME=/home/agent \
    FORGE_AGENTS_DATA_DIR=/agents-data \
    FORGE_AGENTS_GRPC_LISTEN=0.0.0.0:9090 \
    FORGE_AGENTS_HTTP_LISTEN=0.0.0.0:8080
EXPOSE 8080 9090
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/forge-agents-service"]
