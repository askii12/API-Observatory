# syntax=docker/dockerfile:1

# One Dockerfile builds both processes; pick one with --target api|worker.
# Build from the repository root:
#   docker build -f deploy/docker/Dockerfile --target api -t api-observatory-api .

# Build with a supported Go release; go.mod only sets the minimum language
# version (1.26), and older toolchains stop receiving security fixes.
FROM golang:1.27-alpine AS build

WORKDIR /src

# Download modules in their own layer, so code changes reuse it.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .

# Static binaries: the runtime image has no C library.
ENV CGO_ENABLED=0
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api && \
    go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker

# distroless/static: CA certificates and time zones for HTTPS probes, no
# shell or package manager, and a non-root user.
FROM gcr.io/distroless/static-debian12:nonroot AS api

COPY --from=build /out/api /app/api

EXPOSE 8080
# Metrics server: /metrics and /healthz (METRICS_ADDR).
EXPOSE 9101
USER nonroot:nonroot

# The image has no curl, so the binary checks itself (GET /healthz).
HEALTHCHECK --interval=10s --timeout=5s --start-period=15s --retries=3 \
    CMD ["/app/api", "healthcheck"]

ENTRYPOINT ["/app/api"]

FROM gcr.io/distroless/static-debian12:nonroot AS worker

COPY --from=build /out/worker /app/worker

# Metrics server: /metrics and /healthz (METRICS_ADDR).
EXPOSE 9102

USER nonroot:nonroot

ENTRYPOINT ["/app/worker"]
