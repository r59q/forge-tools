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
# changes the event formats the adapters parse.
FROM node:24-alpine@sha256:8a32c8cf649a49915a66e81e7a609223c708d0adabf288ee3f4077d765542f85
RUN apk add --no-cache git ca-certificates ripgrep libgcc libstdc++ && \
    npm install -g --no-fund --no-audit \
      @anthropic-ai/claude-code@2.1.326 \
      @openai/codex@0.169.0 \
      @google/gemini-cli@0.68.0 && \
    npm cache clean --force && \
    addgroup -g 65532 agent && adduser -D -u 65532 -G agent -h /home/agent agent
# Google's musl builds run on Alpine. Pin the release URL and manifest hash
# for each architecture so a rebuild cannot pick up a newer CLI.
ARG TARGETARCH
RUN set -eu; \
    release=1.5.31-6688508300099584; \
    case "$TARGETARCH" in \
      amd64) asset=linux-x64-musl/cli_linux_x64_musl.tar.gz; \
             sha512=11a0ce133eaa77ecfe392b569a25eea1fda26f2a468d975f466dddb16b943c5699d522681913106d2b36f375af59cc3c2878196385224a9208e1dd60e1b5a0f6 ;; \
      arm64) asset=linux-arm-musl/cli_linux_arm64_musl.tar.gz; \
             sha512=7be88be634e9bfa30189c5660c71ef2f0e5b24392c4468ae96b83dbb331880b79b68c7afee190c74f891a7486d52b22da5cea8d9dd71246f30f6ec0269cdb00e ;; \
      *) echo "Antigravity CLI is unavailable for linux/$TARGETARCH" >&2; exit 1 ;; \
    esac; \
    staging=$(mktemp -d); \
    trap 'rm -rf "$staging"' EXIT; \
    wget -O "$staging/agy.tar.gz" "https://storage.googleapis.com/antigravity-public/antigravity-cli/$release/$asset"; \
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
