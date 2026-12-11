# API Observatory

API Observatory is a self-hosted API observability platform for monitoring HTTP endpoints, measuring availability and latency, investigating failures, and notifying teams when service health changes.

> Current stage: project foundation. The repository is intentionally structured as a modular monolith with separately runnable API and worker processes. Avoid premature microservices.

## Product goals

- Register HTTP endpoints to monitor.
- Execute scheduled probes and record status, latency, and response metadata.
- Expose health and metrics endpoints for the platform itself.
- Provide an API for querying monitors and their latest results.
- Add alerting, dashboards, distributed tracing, and anomaly detection incrementally.

## Non-goals for the first milestone

- Full distributed tracing backend.
- AI-generated incident diagnosis.
- Kubernetes deployment.
- Multi-region probe network.
- Complex billing, teams, and RBAC.

## Technology choices

| Area | Choice | Initial role |
|---|---|---|
| Backend | Go | API and probe worker |
| Database | PostgreSQL | Monitors and probe results |
| Cache / queue | Redis | Deferred; introduce when needed |
| Metrics | Prometheus | Platform metrics and scrape target |
| Instrumentation | OpenTelemetry | Traces and metrics instrumentation |
| Frontend | React + TypeScript | Dashboard: monitors, charts, incidents ([web/README.md](web/README.md)) |
| Local environment | Docker Compose | PostgreSQL and supporting services |
| CI | GitHub Actions | Formatting, tests, build |

## Repository layout

```text
api-observatory/
├── cmd/
│   ├── api/                 # HTTP API entry point
│   └── worker/              # Scheduled probe worker entry point
├── internal/
│   ├── config/              # Environment/config loading
│   ├── domain/              # Core entities and domain errors
│   ├── monitor/              # Monitor use cases and interfaces
│   ├── probe/                # HTTP probe execution
│   ├── results/              # Probe result use cases
│   ├── storage/postgres/     # PostgreSQL adapters
│   └── transport/http/       # HTTP handlers, routing, middleware
├── migrations/               # SQL migrations
├── deploy/
│   ├── docker/               # Dockerfiles
│   ├── web/                  # nginx configuration of the dashboard
│   └── prometheus/            # Prometheus configuration
├── web/                      # React dashboard (see web/README.md)
├── docs/
│   ├── adr/                  # Architecture Decision Records
│   ├── api/                  # API contract (openapi.yaml)
│   ├── product/              # Product requirements
│   └── runbooks/             # Operational procedures
├── scripts/                  # Developer scripts
├── .github/workflows/        # CI workflows
├── .env.example
├── .gitignore
├── docker-compose.yml
├── Makefile
└── go.mod
```

## Quick start

Requirements: Go (version declared in `go.mod`), Git, Docker Desktop with Compose.

1. Start dependencies: `docker compose up -d postgres`.
2. Set `DATABASE_URL` in your shell. The processes read environment variables only; `.env` files are not loaded automatically. PowerShell:
   `$env:DATABASE_URL = "postgres://observatory:observatory_dev@localhost:5432/observatory?sslmode=disable"`
3. Run the API: `go run ./cmd/api` (applies migrations on startup).
4. Run the worker in another shell: `go run ./cmd/worker`.
5. Check `http://localhost:8080/healthz`.
6. Create an admin API key; it is printed once (ADR-0006):
   `$env:OBSERVATORY_API_KEY = go run ./cmd/api create-key -name local -role admin`
7. Call the API with it:
   `Invoke-RestMethod http://localhost:8080/api/v1/monitors -Headers @{ Authorization = "Bearer $env:OBSERVATORY_API_KEY" }`

Every `/api/v1` request needs a key; health checks and metrics do not. `admin` keys may do everything, `viewer` keys only read monitors, results, SLOs and incidents. More keys are created and revoked through `/api/v1/api-keys` ([docs/api/openapi.yaml](docs/api/openapi.yaml)).

All variables, defaults and validation rules: [internal/config/README.md](internal/config/README.md). `.env.example` lists them as a template.

### Run everything in Docker

```powershell
docker compose --profile app up -d --build
```

This builds the API, worker and dashboard images and starts them with PostgreSQL; the API listens on `http://localhost:8080` and the dashboard on `http://localhost:8081` (sign in with a `viewer` key to look, an `admin` key to change monitors and notification channels). Add `--profile monitoring` to also start Prometheus on `http://localhost:9090` and Jaeger on `http://localhost:16686` ([deploy/prometheus/README.md](deploy/prometheus/README.md)). Create the first key with `docker compose exec api /app/api create-key -name ops -role admin`. Without `--profile app`, Compose starts only PostgreSQL, as in the steps above. Stop with `docker compose --profile app down`. Details: [deploy/docker/README.md](deploy/docker/README.md).

## Development commands

```bash
make fmt       # format Go code
make test      # run tests
make vet       # run go vet
make run-api   # run API
make infra-up  # start local infrastructure
make infra-down
```

### Integration tests

PostgreSQL integration tests are skipped unless `TEST_DATABASE_URL` is set. They truncate tables, so point it at a dedicated test database, never at a database with real data. With the Compose PostgreSQL running, create it once and run the tests (PowerShell):

```powershell
docker exec api-observatory-postgres createdb -U observatory observatory_test
$env:TEST_DATABASE_URL = "postgres://observatory:observatory_dev@localhost:5432/observatory_test?sslmode=disable"
go test -count=1 ./...
```

They cover the repositories, analytics queries, lease claiming (including concurrent workers) and the worker end to end. All database tests live in `internal/storage/postgres`, because `go test ./...` runs packages in parallel and they share one database.

## Engineering principles

1. Keep domain logic independent from HTTP and database implementations.
2. Prefer explicit interfaces at boundaries; do not create interfaces without a consumer or testing need.
3. Use context propagation and bounded timeouts for I/O.
4. Store timestamps in UTC.
5. Make probe execution safe: restrict targets to valid HTTP(S) URLs, set timeouts, and prevent access to loopback, private, link-local, and cloud metadata addresses in production.
6. Add migrations for schema changes.
7. Every meaningful feature includes tests and documentation.

## Milestones

- M0 — Foundation: repository structure, configuration, health endpoint, local PostgreSQL.
- M1 — Monitor management: create/list/get/update/delete monitors.
- M2 — Probe execution: HTTP checks, latency measurement, result persistence.
- M3 — Scheduling and worker reliability.
- M4 — Alert rules and notification channels.
- M5 — Dashboard and historical analytics.
- M6 — OpenTelemetry, advanced diagnostics, and anomaly detection.

## Security note

A URL-monitoring service can become an SSRF proxy if arbitrary targets are fetched without controls. The probe subsystem must validate destinations, resolve DNS safely, re-check resolved IPs, limit redirects, and block private/reserved ranges. Treat this as a release blocker before exposing the service to untrusted users.
