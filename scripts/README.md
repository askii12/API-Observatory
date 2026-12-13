# Scripts

Local developer and maintenance scripts belong here.

## loadtest

Sends a constant request rate to the API and prints latency percentiles per endpoint. Standard library only, plus the pgx driver for seeding.

```powershell
$env:OBSERVATORY_API_KEY = go run ./cmd/api create-key -name loadtest -role admin
go run ./scripts/loadtest -url http://127.0.0.1:8080 -rate 200 -duration 30s
```

| Flag | Default | Description |
|---|---|---|
| `-url` | `http://localhost:8080` | API under test. Only localhost unless `-allow-non-local` is given: never point it at someone else's deployment |
| `-api-key` | `$OBSERVATORY_API_KEY` | Admin API key: the run creates and deletes monitors. Prefer the variable, so the key stays out of shell history |
| `-rate` | `100` | Requests per second |
| `-duration` | `30s` | How long to send requests |
| `-monitors` | `20` | Monitors created for the run |
| `-results` | `0` | Synthetic probe results per monitor, spread over the last 24 h. Without them, results and analytics queries run on empty tables and look faster than they are |
| `-database-url` | | Database of the API under test; needed only for `-results`. Use a test database |
| `-max-in-flight` | `256` | Requests allowed to wait at once; more are skipped and reported |
| `-timeout` | `5s` | Per-request timeout |
| `-keep` | `false` | Keep the created monitors and results |

How it works:

- **Open-loop load.** Requests start on a fixed schedule whether or not earlier ones have finished. A tool that waits for each response before sending the next would slow down together with the server and hide its latency (coordinated omission). When `-max-in-flight` requests are already waiting, new ones are skipped and counted: the server is saturated.
- **Request mix:** monitor list 20%, monitor 30%, results 30%, analytics 20%, over random test monitors.
- **Own data, cleaned up.** Monitors are created disabled (`loadtest-<timestamp>-NNN`), so the worker never probes them, and deleted at the end, also after Ctrl+C; their probe results go with them (`ON DELETE CASCADE`).

One API key is limited to 20 requests per second (ADR-0015): start the API under test with `RATE_LIMIT_ENABLED=false`, or every request past the limit is answered `429`. Profile the API during a run with pprof (`PPROF_ENABLED=true`, see `docs/ARCHITECTURE.md`, "Profiling"). Measured baseline: `docs/PERFORMANCE.md`.
