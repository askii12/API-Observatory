# syntax=docker/dockerfile:1

# One Dockerfile builds every image; pick one with --target api|worker|web.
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

# The dashboard (ADR-0007): built with Node, served by unprivileged nginx,
# which also proxies /api to the API so the browser sees one origin.
FROM node:22-alpine AS web-build

WORKDIR /web

COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-fund --no-audit

COPY web/ ./
RUN npm run build

FROM nginxinc/nginx-unprivileged:1.30-alpine AS web

# Where nginx proxies /api/ and /healthz; the Compose service name by default.
ENV API_UPSTREAM=http://api:8080

COPY deploy/web/default.conf.template /etc/nginx/templates/default.conf.template
COPY --from=web-build /web/dist /usr/share/nginx/html

EXPOSE 8081

HEALTHCHECK --interval=10s --timeout=5s --start-period=5s --retries=3 \
    CMD ["wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8081/web-healthz"]

FROM gcr.io/distroless/static-debian12:nonroot AS worker

COPY --from=build /out/worker /app/worker

# Metrics server: /metrics and /healthz (METRICS_ADDR).
EXPOSE 9102

USER nonroot:nonroot

ENTRYPOINT ["/app/worker"]
