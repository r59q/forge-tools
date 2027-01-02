# syntax=docker/dockerfile:1
# Build from the repository root:
#   docker build -f forge-linker/service/Dockerfile -t forge-linker-service .

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:d200d2dd76b03a99b52651fd1325aff7dcd35422c35c01bac56571b0507f3deb AS build
WORKDIR /src
COPY forge-core/forgeapi/go.mod forge-core/forgeapi/
COPY forge-core/servicekit/go.mod forge-core/servicekit/go.sum forge-core/servicekit/
COPY forge-connector/library/go.mod forge-connector/library/go.sum forge-connector/library/
COPY forge-context/library/go.mod forge-context/library/go.sum forge-context/library/
COPY forge-repositories/library/go.mod forge-repositories/library/
COPY forge-repositories/service/go.mod forge-repositories/service/go.sum forge-repositories/service/
COPY forge-issues/library/go.mod forge-issues/library/
COPY forge-issues/service/go.mod forge-issues/service/go.sum forge-issues/service/
COPY forge-checkouts/library/go.mod forge-checkouts/library/
COPY forge-checkouts/service/go.mod forge-checkouts/service/go.sum forge-checkouts/service/
COPY forge-changes/library/go.mod forge-changes/library/
COPY forge-changes/service/go.mod forge-changes/service/go.sum forge-changes/service/
COPY forge-code/library/go.mod forge-code/library/
COPY forge-code/service/go.mod forge-code/service/go.sum forge-code/service/
COPY forge-actions/library/go.mod forge-actions/library/
COPY forge-actions/service/go.mod forge-actions/service/go.sum forge-actions/service/
COPY forge-reactor/library/go.mod forge-reactor/library/go.sum forge-reactor/library/
COPY forge-reactor/service/go.mod forge-reactor/service/go.sum forge-reactor/service/
COPY forge-symbols/library/go.mod forge-symbols/library/go.sum forge-symbols/library/
COPY forge-evidence/library/go.mod forge-evidence/library/
COPY forge-linker/library/go.mod forge-linker/library/go.sum forge-linker/library/
COPY forge-linker/service/go.mod forge-linker/service/go.sum forge-linker/service/
WORKDIR /src/forge-linker/service
RUN --mount=type=cache,target=/go/pkg/mod go mod download
WORKDIR /src
COPY forge-core/forgeapi/ forge-core/forgeapi/
COPY forge-core/servicekit/ forge-core/servicekit/
COPY forge-connector/library/ forge-connector/library/
COPY forge-context/library/ forge-context/library/
COPY forge-repositories/library/ forge-repositories/library/
COPY forge-repositories/service/ forge-repositories/service/
COPY forge-issues/library/ forge-issues/library/
COPY forge-issues/service/ forge-issues/service/
COPY forge-checkouts/library/ forge-checkouts/library/
COPY forge-checkouts/service/ forge-checkouts/service/
COPY forge-changes/library/ forge-changes/library/
COPY forge-changes/service/ forge-changes/service/
COPY forge-code/library/ forge-code/library/
COPY forge-code/service/ forge-code/service/
COPY forge-actions/library/ forge-actions/library/
COPY forge-actions/service/ forge-actions/service/
COPY forge-reactor/library/ forge-reactor/library/
COPY forge-reactor/service/ forge-reactor/service/
COPY forge-symbols/library/ forge-symbols/library/
COPY forge-evidence/library/ forge-evidence/library/
COPY forge-linker/library/ forge-linker/library/
COPY forge-linker/service/ forge-linker/service/
WORKDIR /src/forge-linker/service
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/forge-linker-service ./cmd/forge-linker-service

RUN mkdir -m 0700 -p /out/data

FROM alpine:3.23@sha256:ff7f0c727dd796aa36787bfcd9a64bf35a6ce72a73451b3359fde849b6703d63
RUN apk add --no-cache git ca-certificates && \
    addgroup -g 65532 linker && adduser -D -u 65532 -G linker linker
COPY --from=build /out/forge-linker-service /usr/local/bin/forge-linker-service
# Keep linker databases out of /data so checkout volumes can mount read-only at /data.
COPY --from=build --chown=65532:65532 --chmod=0700 /out/data /linker-data
VOLUME ["/linker-data"]
ENV FORGE_LINKER_DATA_DIR=/linker-data \
    FORGE_LINKER_GRPC_LISTEN=0.0.0.0:9090 \
    FORGE_LINKER_HTTP_LISTEN=0.0.0.0:8080
EXPOSE 8080 9090
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/forge-linker-service"]
