# syntax=docker/dockerfile:1

# The binary is static Go, so the build stage runs on the build machine's own
# platform and cross-compiles: multi-arch builds don't need emulation.
FROM --platform=$BUILDPLATFORM golang:1.27@sha256:5f1b98fa02fe396ebce2a0227a0e08309e11792915b9dd2e1f71053d7e7e6666 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go test ./...
# Release builds pass the version from the Git tag (e.g. 1.2.3).
ARG VERSION=0.0.0-dev
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/mattoddie/starling-mcp/internal/tools.Version=${VERSION}" \
      -o /out/starling-mcp ./cmd/starling-mcp

# Distroless: no shell, no package manager, just CA certificates, tzdata and a
# non-root user (65532), so there is very little for CVE scanners to find.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:aafe993665bf6200db38a02c11a9351e782a84b6a45e7f33b6695638c88e3931
LABEL org.opencontainers.image.title="starling-mcp" \
      org.opencontainers.image.description="MCP server for Starling Bank (unofficial, read-only)" \
      org.opencontainers.image.source="https://github.com/mattoddie/starling-mcp" \
      org.opencontainers.image.documentation="https://starling-mcp.mattoddie.dev/docs/" \
      org.opencontainers.image.licenses="MIT" \
      io.modelcontextprotocol.server.name="io.github.mattoddie/starling-mcp"
COPY --from=build /out/starling-mcp /starling-mcp
# The server keeps no state: the access token comes from the environment, so
# there is no volume.
ENV MCP_TRANSPORT=http \
    MCP_HTTP_HOST=0.0.0.0 \
    MCP_HTTP_PORT=8080
USER nonroot:nonroot
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 CMD ["/starling-mcp", "healthcheck"]
ENTRYPOINT ["/starling-mcp"]
