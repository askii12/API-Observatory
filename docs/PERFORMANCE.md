# Performance baseline

Measured with `scripts/loadtest` on 2026-12-10. Numbers depend on the machine; use them to compare runs on the same machine, not as capacity guarantees.

## Setup

- One API process (Go 1.27, Windows 11, 8 logical CPUs), tracing off, log level `warn`.
- PostgreSQL 17 in Docker on the same machine; the load generator ran there too, so all three shared the CPUs.
- 20 monitors with 1,440 probe results each (one per minute over 24 h): `-monitors 20 -results 1440`.
- Database pool: 10 connections (`internal/storage/postgres/db.go`).

## Results

| Target rate | Achieved | p50 | p95 | p99 | Errors |
|---|---|---|---|---|---|
| 200 req/s | 200 req/s | 1.3 ms | 8.2 ms | 9.8 ms | 0 |
| 1000 req/s | 970 req/s | 3.2 ms | 40 ms | 69 ms | 0 |
| 2000 req/s | 1315 req/s (saturated) | 33 ms | 392 ms | 721 ms | 0 |

Per endpoint at 1000 req/s (p50 / p99): monitor list 1.6 / 32 ms, monitor 1.5 / 32 ms, results 3.5 / 47 ms, analytics 24.5 / 102 ms.

The API saturates at about **1,300 req/s** in this setup: beyond that, latency grows and the generator skips requests. No request failed at any rate.

## Findings

1. **Analytics dominates the CPU.** A CPU profile at 1000 req/s puts 38% of the CPU in the analytics handler, which serves 20% of the requests. About half of that is JSON encoding: the default response (24 h in 5-minute buckets, availability and latency timelines) holds 576 buckets and is about **95 KB, even for a monitor with no results**. The rest is the timeline queries and scanning their rows.
2. **The rest of the CPU** is network I/O system calls, garbage collection and row scanning; there is no single hot spot in the request path, logging or metrics.

## Worker write path with alerting (M4)

Since ADR-0004 the worker saves a result with `Record`: one transaction that locks the monitor row, inserts the result, updates the alert counters and opens or resolves an incident. Measured sequentially against the local Docker PostgreSQL, 3 × 2000 writes for one monitor:

| Write | Time per result |
|---|---|
| `Create` (plain insert, before M4) | ~1.4 ms |
| `Record` | ~3.9 ms |

The extra cost is the round trips (five statements instead of one) and the explicit transaction. It does not matter at the current scale: a probe itself takes tens to thousands of milliseconds, and the row lock only serializes results of the same monitor, so different monitors are written in parallel.

## Possible next steps

Not done yet; each needs its own measurement:

- **Compress responses** (gzip): a 95 KB analytics response compresses well; costs CPU, saves bandwidth for clients.
- **Smaller default analytics response:** e.g. a coarser default bucket. Changes the API contract, so it needs a decision.
- **Export database pool statistics** (`sql.DBStats`: open connections, wait count and wait time) as metrics, to see whether the 10-connection pool limits throughput before the CPU does.

## Reproduce

```powershell
$env:DATABASE_URL = "postgres://observatory:observatory_dev@localhost:5432/observatory_test?sslmode=disable"
$env:HTTP_ADDR = "127.0.0.1:18080"; $env:METRICS_ADDR = "127.0.0.1:19101"
$env:PPROF_ENABLED = "true"; $env:LOG_LEVEL = "warn"
$env:RATE_LIMIT_ENABLED = "false"  # one key at 1000 req/s is far over the per-key limit (ADR-0015)
go run ./cmd/api
```

In a second terminal:

```powershell
$env:OBSERVATORY_API_KEY = go run ./cmd/api create-key -name loadtest -role admin
go run ./scripts/loadtest -url http://127.0.0.1:18080 -rate 1000 -duration 30s -results 1440 -database-url "postgres://observatory:observatory_dev@localhost:5432/observatory_test?sslmode=disable"
go tool pprof -top "http://127.0.0.1:19101/debug/pprof/profile?seconds=20"
```
