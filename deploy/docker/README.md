# Docker

[`Dockerfile`](Dockerfile) builds both processes from one build stage; choose one with `--target`:

```powershell
docker build -f deploy/docker/Dockerfile --target api -t api-observatory-api .
docker build -f deploy/docker/Dockerfile --target worker -t api-observatory-worker .
```

Build from the repository root: it is the build context, and [`.dockerignore`](../../.dockerignore) keeps `.git`, `.env` files and docs out of it.

## Images

- Static binaries (`CGO_ENABLED=0`) on `gcr.io/distroless/static-debian12:nonroot`: CA certificates and time zones for HTTPS probes, no shell or package manager, running as a non-root user. About 22 MB each.
- Built with Go 1.27, a supported release; `go.mod` only sets the minimum language version. Keep the image tag in step with `GO_VERSION` in `.github/workflows/ci.yml`.
- Configuration comes from environment variables only, as described in [internal/config/README.md](../../internal/config/README.md). Compose sets `LOG_FORMAT=json`.

## Health checks

The API image declares a `HEALTHCHECK` that runs `/app/api healthcheck`. The image has no curl, so the binary checks itself: it requests `/healthz` on the address from `HTTP_ADDR` and exits 0 or 1. It uses liveness, not readiness, so a database outage does not mark the container unhealthy; `/readyz` remains the endpoint for routing traffic.

The worker has no HTTP server and no health check. It survives database errors and retries, and `restart: unless-stopped` restarts it if the process exits. A health endpoint is planned together with worker metrics.

## Compose

`docker compose --profile app up -d --build` starts PostgreSQL, the API and the worker. Add `--profile monitoring` for Prometheus and Jaeger (see `deploy/prometheus/README.md`). The application services are in the `app` profile so that `docker compose up -d` still starts only PostgreSQL for local development.

- The API waits for PostgreSQL to be healthy and applies migrations on startup.
- The worker waits for the API to be healthy, which means the schema exists.
- The worker has no fixed container name, so it can run several replicas: `docker compose --profile app up -d --scale worker=3`. Leases ensure each monitor is probed by one worker at a time.
- `stop_grace_period` is longer than each process's shutdown timeout (API 20s > `HTTP_SHUTDOWN_TIMEOUT` 15s, worker 40s > `WORKER_SHUTDOWN_TIMEOUT` 30s plus the 5s lease cleanup). Otherwise Docker sends SIGKILL before in-flight requests and probes finish. Raise it if you raise those timeouts.
