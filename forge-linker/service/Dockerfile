# syntax=docker/dockerfile:1
# Build from the repository root:
#   docker build -f forge-linker/service/Dockerfile -t forge-linker-service .

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:d200d2dd76b03a99b52651fd1325aff7dcd35422c35c01bac56571b0507f3deb AS build
WORKDIR /src
COPY forge-core/forgeapi/go.mod forge-core/forgeapi/
COPY forge-core/servicekit/go.mod forge-core/servicekit/go.sum forge-core/servicekit/
COPY forge-context/library/go.mod forge-context/library/go.sum forge-context/library/
COPY forge-linker/library/go.mod forge-linker/library/go.sum forge-linker/library/
COPY forge-linker/service/go.mod forge-linker/service/go.sum forge-linker/service/
WORKDIR /src/forge-linker/service
RUN --mount=type=cache,target=/go/pkg/mod go mod download
WORKDIR /src
COPY forge-core/forgeapi/ forge-core/forgeapi/
COPY forge-core/servicekit/ forge-core/servicekit/
COPY forge-context/library/ forge-context/library/
COPY forge-linker/library/ forge-linker/library/
COPY forge-linker/service/ forge-linker/service/
WORKDIR /src/forge-linker/service
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/forge-linker-service ./cmd/forge-linker-service

RUN mkdir -m 0700 -p /out/data

FROM gcr.io/distroless/static-debian13:nonroot@sha256:18f4cc26c9ffa7f20a359298be7deadac5c607c8e03a02b8119f1a5fc2f82c99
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
