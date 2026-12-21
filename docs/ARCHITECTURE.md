# Architecture — API Observatory

- Status: Initial architecture
- Style: Modular monolith with separately runnable API and worker processes

## 1. Context

The platform has two execution paths:
- Control plane: manages monitor configuration and exposes query APIs.
- Probe worker: executes scheduled HTTP checks and stores results.

They share domain packages and database schema but run as separate processes. This keeps deployment simple while allowing independent scaling later.

## 2. Container-level view

```mermaid
flowchart LR
    U[Developer] --> UI[React dashboard - nginx]
    U --> API[Go HTTP API]
    UI -- "/api proxy" --> API
    API --> DB[(PostgreSQL)]
    W[Go Probe Worker] --> DB
    W --> TARGET[Monitored HTTP APIs]
    PROM[Prometheus] --> API
    PROM --> W
```

## 3. Main components

### API process
- HTTP routing, middleware, validation, and response mapping.
- Monitor CRUD use cases.
- Incident queries and notification channel CRUD; sends test events to channels on request.
- AI incident summaries on request (ADR-0012): `internal/summary` sends aggregates of an incident's checks, never the monitor URL, to the Claude API and stores the plain-text answer on the incident. Off unless `AI_SUMMARIES_ENABLED`.
- Query monitor and result data, analytics and availability SLOs.
- The public status page (ADR-0013): `GET /api/v1/status`, without a key, for monitors marked `public`, ordered by their status page group and then by name (ADR-0022); computed at most every 30 seconds per process and cached.
- Maintenance windows (ADR-0016): CRUD under `/api/v1/maintenance-windows`, reads for viewers, changes for admins. A window covers 1–1000 monitors for at most 7 days; it may already have started but not ended, and an ended window cannot change.
- Health/readiness endpoints.
- Prometheus metrics endpoint.

### Web dashboard
- Static React + TypeScript app in `web/`, served by its own nginx container that also proxies `/api` to the API, so the browser sees one origin (ADR-0007).
- Views over the public API, plus monitor, notification channel and maintenance window changes for `admin` keys; signs in with an API key kept in `sessionStorage`.
- `/status`, the public status page (ADR-0013), is the one view that needs no key.

### Worker process
- Finds monitors due for execution in its location (`WORKER_LOCATION`, ADR-0011): every monitor has a schedule per location in `monitor_locations`, so each location checks every monitor. On every poll a worker marks its location active in `worker_locations` and adds the schedules its location is missing.
- Runs bounded HTTP probes. Each check is a `GET` or `HEAD` with the monitor's headers (ADR-0021); header values are stored as is, like channel secrets, and never returned, logged or recorded in the audit log. A check succeeds on a response in time with an expected status code (any 2xx or 3xx unless the monitor lists codes) and, when the monitor sets `body_contains`, that text in the first 64 KiB of the body (ADR-0019); a failed body check never stores the body or the expected text.
- Normalizes outcomes.
- Persists results.
- Deletes probe results and settled notifications past their retention (`internal/retention`, ADR-0005), schedules of locations inactive for 24 hours (ADR-0011), and daily check counts older than 90 days (ADR-0013), and maintenance windows that ended more than 90 days ago (ADR-0016): hourly, in batches of 10,000 rows, by one worker at a time (PostgreSQL advisory lock).
- Marks each check made in a maintenance window of its monitor (ADR-0016) and opens no incident for it then. The location counters go on, so a monitor still down after the window gets its `down` incident with the first check after it. Rule incidents (burn rates, anomalies) do not open in a window either; open incidents resolve as usual.
- Applies results to alert rules and delivers queued notifications (`internal/notify`): a notifier loop claims due outbox rows with leases, sends each to its channel (a signed webhook, a Slack incoming webhook or email over SMTP) and schedules retries (ADR-0004, ADR-0014).
- Runs a rule loop once a minute (`internal/worker/rules.go`), one worker at a time (advisory lock). It opens or resolves rule incidents, with their notifications, in a transaction that locks the monitor row:
  - SLO burn rates (ADR-0009): counts the checks of monitors with an SLO in one query; `slo_burn_fast` and `slo_burn_slow` incidents.
  - Latency anomalies (ADR-0010): compares the median of recent successful checks with a 7-day baseline (median and MAD) recomputed hourly into `latency_baselines`; `latency_anomaly` incidents.
  - TLS certificate expiry (ADR-0017): per monitor, the latest expiry each location recorded in the last 24 hours, the earliest across locations, against the monitor's `tls_expiry_days`; `tls_expiry` incidents.
  - Daily check counts (ADR-0013): every 10 minutes recomputes yesterday's and today's counts into `monitor_daily_checks`, for the status page.
  - Incident reminders (ADR-0023): in one statement, queues a `reminder` notification per enabled channel for each open, unacknowledged `down` incident whose monitor has `reminder_minutes` set, alerts on and no active maintenance window, once that many minutes have passed since the last reminder or the opening.
- Emits worker metrics and structured logs.

### PostgreSQL
- `monitors`: target configuration.
- `monitor_locations`: per monitor and location, the schedule and lease, the `down` rule's counters and whether that location is down (ADR-0011).
- `worker_locations`: each location and when one of its workers last polled; active while seen in the last 2 minutes.
- `probe_results`: immutable record of each execution, with the `location` it ran from. `tls_expires_at` is the earliest expiry in the certificate chain an `https` response came over, leaving out the root (ADR-0017). `maintenance` is set when it ran in a maintenance window, never recomputed: such checks are left out of availability, the SLO, burn rates, latency baselines and anomalies, and the status page counts (ADR-0016). Deleted after `RETENTION_PROBE_RESULTS` (30 days by default, ADR-0005).
- `incidents`: periods during which a monitor broke a rule: `down` (consecutive failures in a majority of active locations, ADR-0004, ADR-0011), an SLO burn rate (`slo_burn_fast`, `slo_burn_slow`, ADR-0009) , a latency anomaly (`latency_anomaly`, ADR-0010) or an expiring TLS certificate (`tls_expiry`, ADR-0017); at most one open per monitor and kind. An admin may add an AI summary (`summary`, `summary_model`, `summary_created_at`, ADR-0012). An admin may acknowledge an open incident (`acknowledged_at`, the key's ID and name), which stops its reminders; `reminded_at` and `reminder_count` track them (ADR-0023).
- `latency_baselines`: each monitor's usual latency (median and MAD of the past week's successful checks), recomputed hourly by the rule loop (ADR-0010).
- `monitor_daily_checks`: checks and failures per monitor and UTC day, all locations together, kept 90 days whatever the probe result retention, for the status page (ADR-0013).
- `maintenance_windows`, `maintenance_window_monitors`: planned maintenance, one-off, with the monitors it covers (ADR-0016). The title is public when a window covers a public monitor.
- `notification_channels`: where notifications go, of type `webhook`, `slack` or `email`; an enabled channel receives every incident (ADR-0004, ADR-0014), or with `tags` only incidents of monitors that have any of them (ADR-0024), routed when each notification is queued. Checks tie the fields to the type: a URL for webhook and Slack, 1–10 recipients for email, a signing secret for webhooks only, stored but never returned by the API. The type cannot change.
- `notifications`: the outbox. One row per incident change and channel, plus one per reminder and channel numbered by `sequence` (ADR-0023), written in the transaction that opened or resolved the incident and delivered later by the worker. Sent and failed rows are deleted after `RETENTION_NOTIFICATIONS` (30 days); incidents are kept.
- `audit_events`: the audit log (ADR-0020). One row per successful change of a monitor, notification channel, maintenance window or API key: the key and its name, the action, the target and its name, and the names of the fields an update changed, never their values. Written by the API after the change, outside its transaction, and by `api create-key`. No foreign keys, so events outlive what they name. Deleted after `RETENTION_AUDIT_LOG` (365 days).
- `api_keys`: API keys with their role (`admin` or `viewer`), stored as SHA-256 hashes; the key itself is shown once, when created (ADR-0006).

### Redis (deferred)
Do not add Redis until a concrete need exists, such as distributed scheduling, queue buffering, or shared rate limiting. Rate limits are per process for now (ADR-0015). PostgreSQL-backed scheduling is sufficient for the first single-instance milestone.

### Prometheus
Scrapes metrics about the platform itself (request counts, request duration, probe outcomes, worker activity). Historical per-monitor results remain in PostgreSQL initially.

### OpenTelemetry
Instrument inbound HTTP requests, database operations, and worker probe execution. Exporter/backend selection is deployment configuration, not domain logic.

## 4. Key data flow

1. User creates a monitor through the API.
2. API validates and stores it.
3. Each location's workers select its due schedules of enabled monitors.
4. Worker executes an HTTP request with timeout and redirect restrictions.
5. Worker writes a probe result and, in the same transaction, applies it to the monitor's alert rule: updates its location's counters and `down` flag, and opens the incident when more than half of the active locations are down or resolves it when half or fewer are, queueing a notification for each enabled channel (ADR-0004). Then it schedules the next run.
6. API serves current state and historical results.

## 5. Initial domain model

### Monitor
- `id`: UUID
- `name`: human-readable label
- `url`: HTTP(S) target
- `interval_seconds`: polling interval
- `timeout_ms`: request timeout
- `enabled`: whether checks are scheduled
- `alerts_enabled`, `failure_threshold`, `recovery_threshold`: the alert rule (defaults: on, 3, 1)
- `slo_target`: availability objective in percent over a rolling 28 days, or null for none (ADR-0008). `GET /api/v1/monitors/{id}/slo` reports availability, error budget and burn rates for the last 1 h, 6 h, 24 h and 72 h, counted from `probe_results` in one query
- `public`, `public_name`: shown on the public status page, under `public_name` when set (ADR-0013)
- `created_at`, `updated_at`: UTC timestamps
- `next_run_at`: UTC timestamp; the earliest of its active locations. `GET /api/v1/monitors/{id}/locations` reports each active location's latest check and `down` state

### ProbeResult
- `id`: UUID
- `monitor_id`: UUID
- `checked_at`: UTC timestamp
- `success`: boolean
- `status_code`: nullable integer
- `latency_ms`: nullable integer
- `error_kind`: nullable controlled category
- `error_message`: nullable sanitized short message

### Incident
- `id`: UUID
- `monitor_id`: UUID
- `kind`: `down`, `slo_burn_fast`, `slo_burn_slow`, `latency_anomaly` or `tls_expiry`
- `opened_at`: `checked_at` of the probe that opened it, or the time of the rule evaluation
- `resolved_at`: likewise for resolving; null while open
- `failure_count`: when it opened, consecutive failures (down), failed checks in the long window (burn rate) , recent checks compared (latency anomaly) or 1 (TLS expiry)
- `last_error`: error of the latest failed probe while open (down), or what opened it

## 6. Reliability and concurrency

- Claim due work atomically in PostgreSQL (for example `FOR UPDATE SKIP LOCKED`).
- Set a lease/claim timestamp or claim token to recover work after worker crashes.
- Use bounded worker concurrency.
- Set explicit HTTP, database, and shutdown timeouts.
- Avoid holding database transactions open while making outbound HTTP requests.
- Make result persistence idempotent where practical.

### Logging

- Both processes log with `log/slog` to stderr; `LOG_LEVEL` and `LOG_FORMAT` (`text` or `json`) select level and format.
- API: one `http request` record per request, correlated by `request_id` (`X-Request-ID` header). Errors behind `500` responses are logged with the same `request_id` and are not returned to clients.
- Worker: records carry `worker_id`, and per-monitor failures carry `monitor_id`.
- Never logged: query strings, request headers, `DATABASE_URL`.

### Tracing

OpenTelemetry tracing, exported over OTLP/HTTP. It is off unless `OTEL_EXPORTER_OTLP_ENDPOINT` is set; then the processes install a global tracer provider (`internal/tracing`), and otherwise OpenTelemetry's no-op provider makes instrumentation nearly free.

- API: one server span per request (`Trace` middleware), named after the route pattern (`GET /api/v1/monitors/{id}`), with method, path, `http.route` and status code. A `429` adds `rate_limit.scope`. Only `5xx` marks a span as failed. A W3C `traceparent` header from the caller is continued.
- AI summaries: a `summarise incident` child span around the Claude API call, with the incident ID, the model, token counts and stop reason; never the prompt or the summary.
- Worker: one trace per processed monitor (`process monitor`, a new root even though monitors are claimed in batches), with `monitor.id`, `worker.id` and `worker.location`. Child spans: `probe` (`probe.status`, latency, response status code) and the queries saving the result and settling the lease. A failed probe (endpoint down) is a result, not a span error; a lost lease is not an error either. The probe request carries no trace headers: monitored endpoints are third-party, and the probe must send exactly the request the monitor describes. The monitor URL is never recorded, since its query string may hold credentials.
  When a result opens or resolves an incident, `process monitor` also carries `incident.transition`, `incident.id` and `incident.notifications`.
- Rule loop: one trace per round (`evaluate rules`, a new root) with `rules.burn_candidates`, `rules.anomaly_candidates`, `rules.tls_candidates`, `rules.reminders` and `rules.changes`, and the queries under it.
- Notifier: one trace per delivery attempt (`deliver notification`, a new root), with `notification.id`, `notification.event`, `notification.attempt`, `notification.outcome` (`sent`, `retry`, `failed`), `incident.id`, `channel.id` and `channel.type`. Child spans: `send webhook` (client, for every channel type despite its name, with the receiver's HTTP status code when there is one) and the query recording the outcome. Only a notification given up, or an outcome that could not be recorded, marks the trace as failed; a lost lease does not. Webhook requests carry no trace headers, and the channel URL and secret are never recorded.
- Database: a client span per query (pgx `QueryTracer`, `internal/storage/postgres`), named after the SQL command (`SELECT`, `UPDATE`), with the parameterized SQL text; argument values are never recorded. Only queries inside an existing trace get a span, so the worker's claim polls and migrations do not create one-span traces.
- Logs: API request and handler logs, and worker failure logs, carry `trace_id`, so a trace can be found from a log line and back.
- Spans are flushed at shutdown with a 5 s deadline; an unreachable collector is logged as a warning and never stops the process.
- Compose: the `monitoring` profile includes Jaeger (UI on `http://localhost:16686`, traces in memory). See `deploy/prometheus/README.md`, "Traces".

### Metrics

Prometheus metrics (ADR-0003) are served on a separate port, `METRICS_ADDR`, not next to the public API: they expose internals. Each process uses its own registry (`internal/metrics`); labels never identify a monitor.

API (`:9101`): `/metrics` and `/healthz` (liveness, same as the public `/healthz`).

| Metric | Type | Meaning |
|---|---|---|
| `observatory_http_requests_total{method,route,code}` | counter | Requests by method, matched route and status code |
| `observatory_http_request_duration_seconds{method,route}` | histogram | Request duration |
| `observatory_http_requests_in_flight` | gauge | Requests being served |
| `observatory_http_rate_limited_total` | counter | Requests refused with `429`, by `scope`: `key`, `ip` or `auth` (ADR-0015) |
| `observatory_api_incident_summaries_total{result}` | counter | AI incident summaries (ADR-0012): `completed`, `refused` or `error`; only with `AI_SUMMARIES_ENABLED` |
| `observatory_api_audit_write_failures_total` | counter | Changes made whose audit event could not be written (ADR-0020); the change stands, so any increase is a gap in the audit log |
| `observatory_api_incident_summary_tokens_total{type}` | counter | Claude API tokens they used: `input` or `output` |

`route` is the ServeMux pattern (`GET /api/v1/monitors/{id}`), never the raw path. Paths that match no route are labelled `unmatched` and unknown methods `other`, so clients cannot create new time series.

Worker (`:9102`): `/metrics` and `/healthz`.

| Metric | Type | Meaning |
|---|---|---|
| `observatory_worker_info{location}` | gauge | Always 1; the location this worker checks from |
| `observatory_worker_monitors_claimed_total` | counter | Monitors claimed for probing |
| `observatory_worker_claim_errors_total` | counter | Failed claims, e.g. PostgreSQL unavailable |
| `observatory_worker_monitor_failures_total{reason}` | counter | `lease_lost` or `error` |
| `observatory_worker_results_discarded_total` | counter | Results of monitors deleted during the probe |
| `observatory_worker_monitors_in_flight` | gauge | Monitors being probed or saved (at most `WORKER_CONCURRENCY`) |
| `observatory_worker_last_poll_timestamp_seconds` | gauge | When the poll loop last completed a poll |
| `observatory_worker_probes_total{result}` | counter | Probes by `success` or `failure` of the endpoint |
| `observatory_worker_probe_duration_seconds` | histogram | Probe duration including DNS, up to 30 s |
| `observatory_worker_incidents_total{kind,transition}` | counter | Incidents `opened` or `resolved`, by kind: `down` (probe results), `slo_burn_fast`, `slo_burn_slow`, `latency_anomaly`, `tls_expiry` |
| `observatory_worker_rule_runs_total{result}` | counter | Rule loop rounds: `completed`, `skipped` (another worker holds the lock) or `error` |
| `observatory_worker_incident_reminders_total` | counter | Reminders queued for open, unacknowledged `down` incidents, one per incident whatever the number of channels (ADR-0023) |
| `observatory_worker_rule_run_duration_seconds` | histogram | Duration of completed rule rounds |
| `observatory_worker_latency_baseline_refreshes_total{result}` | counter | Hourly baseline refreshes: `completed` or `error` |
| `observatory_worker_latency_baseline_refresh_duration_seconds` | histogram | Duration of completed baseline refreshes |
| `observatory_worker_daily_checks_refreshes_total{result}` | counter | Refreshes of daily check counts for the status page: `completed` or `error` (ADR-0013) |
| `observatory_incidents_suppressed_total{kind}` | counter | Incident openings skipped because the monitor was in a maintenance window, by kind; counted on every check or rule round that would have opened one (ADR-0016) |
| `observatory_notifier_deliveries_total{outcome}` | counter | Recorded delivery attempts: `sent`, `retry` (failed, retried later) or `failed` (given up) |
| `observatory_notifier_record_failures_total{reason}` | counter | Attempts whose outcome was not recorded: `lease_lost` (another worker took over and counts it) or `error` |
| `observatory_notifier_claim_errors_total` | counter | Failed claims of due notifications |
| `observatory_notifier_delivery_duration_seconds` | histogram | Send duration (webhook or Slack request, SMTP conversation), up to the 10 s timeout |
| `observatory_incidents_open` | gauge | Open incidents, all monitors |
| `observatory_notifications_pending` | gauge | Notifications not yet sent or given up, including those waiting for a retry |
| `observatory_notifications_overdue_seconds` | gauge | How long the most overdue pending notification has been due; grows when delivery stalls |
| `observatory_alerting_state_errors_total` | counter | Scrapes in which the three gauges above could not be read |
| `observatory_retention_deleted_rows_total{table}` | counter | Rows deleted past their retention: `probe_results`, `notifications`, `monitor_locations` (inactive locations), `monitor_daily_checks`, `maintenance_windows` or `audit_events` |
| `observatory_retention_runs_total{result}` | counter | Pruning rounds: `completed`, `skipped` (another worker holds the lock) or `error` |
| `observatory_retention_last_success_timestamp_seconds` | gauge | This worker's last completed round; with several workers only the lock holder advances it, so alert on `max()` |

The last four are read from PostgreSQL at scrape time (2 s timeout). Every worker reports the same global values, so aggregate them with `max()`, not `sum()`. If the query fails the gauges are missing from that scrape, rather than failing the whole scrape; alert on `absent()` or on the error counter.

Plus the standard Go runtime (`go_*`) and process (`process_*`) metrics.

Scrape configuration for the Compose stack: `deploy/prometheus/prometheus.yml` (profile `monitoring`).

The worker `/healthz` returns `503` when the poll loop has not completed a poll within `WORKER_POLL_INTERVAL + WORKER_LEASE_DURATION` (65 s by default), for example because a database call hangs. Failed polls count as progress: a worker retrying while PostgreSQL is down is alive, and restarting it would not help.

### Profiling

With `PPROF_ENABLED=true`, the metrics server of the API or the worker also serves `net/http/pprof` under `/debug/pprof/`, on the internal metrics port and never on the public API port. It is off by default: profiles expose internals (command line, symbols, heap contents) and a CPU profile costs CPU while it runs. With pprof on, the metrics server's write timeout is 65 s instead of 10 s, since pprof refuses a CPU profile or trace longer than the timeout; profiles up to 60 s work.

```powershell
go tool pprof -http=:8000 "http://localhost:9101/debug/pprof/profile?seconds=20"
```

Load testing (`scripts/loadtest`) and the measured baseline: `docs/PERFORMANCE.md`.

### Process lifecycle

API (`cmd/api`):
- SIGINT/SIGTERM starts a graceful shutdown: the listener closes at once, idle connections are closed, and in-flight requests get up to 15 s to finish. Connections still open after that are closed forcibly and the process exits with an error.
- A second signal terminates the process immediately.
- The PostgreSQL pool is closed only after the HTTP server has stopped.
- Server timeouts: read header 5 s, read 15 s, write 30 s (covers the slowest analytics query), idle 60 s.

Worker (`cmd/worker`):
- A failed poll (for example, PostgreSQL temporarily unavailable) is logged and retried on the next tick; the worker does not exit.
- A failure of one monitor is logged with `monitor_id` and does not affect the rest of the batch.
- Losing a lease (`domain.ErrLeaseLost`: lease expired, monitor reclaimed or deleted) is logged as a warning.
- A monitor deleted while being probed has nowhere to store its result: the repository reports `domain.ErrNotFound` (from the foreign key), and the worker discards the result and logs it at info level.
- SIGINT/SIGTERM starts a graceful shutdown: no new monitors are claimed, and in-flight probes get up to `ShutdownTimeout` (30 s) to finish and save their results. Probes still running after that are cancelled and their leases released, so the monitors are retried after one poll interval. Lease cleanup has its own 5 s deadline.
- A second signal terminates the process immediately; leases of interrupted probes then expire after `LeaseDuration` (60 s).
- The notifier runs next to the monitor loop and stops on the same signal. Deliveries in flight finish (at most 10 s, inside `ShutdownTimeout`) and record their outcome; nothing is lost if the process dies instead: unsettled notifications are reclaimed when their 1-minute lease expires, so a receiver may get one twice (at-least-once delivery, deduplicated by `X-Observatory-Delivery`).
- A notification is retried after 30 s, 1 min, 5 min, 15 min, then hourly, 10 attempts in all (about 5 h 20 min); a 4xx other than 408 and 429 fails it at once. Notifications to a disabled channel wait and are delivered if it is enabled again.
- The container stop grace period must exceed `ShutdownTimeout` plus the cleanup deadline, otherwise the process is killed mid-drain. Compose sets 40 s (see `deploy/docker/README.md`).

## 7. Security boundaries

- Only allow `http` and `https`.
- Reject URL credentials and malformed hosts.
- Block loopback, private, link-local, multicast, unspecified, and reserved IP ranges.
- Resolve DNS and validate every resolved address; protect against DNS rebinding by dialing the validated IP.
- Revalidate every redirect target and limit redirect count.
- Set response body size limits.
- Do not forward ambient credentials, cookies, or internal headers.
- Sanitize error messages and never log authorization headers or secrets.
- Webhook delivery uses the same protections as probes (`probe.SafeHTTP`: public addresses only, the validated IP is dialed, no redirects, no proxy) and a 10 s timeout. Requests carry the monitor's ID and name, never its URL. The channel secret is write-only in the API and only signs requests (HMAC-SHA256); delivery errors are stored and logged without the channel URL.
- Slack delivery goes through the same SSRF-protected client and timeout; the URL must be `https://hooks.slack.com/services/...`, and because it holds a token it is treated like a webhook URL. Slack messages and emails carry what webhooks carry (monitor name, incident kind, times, failure count, last error), never the monitor URL or AI summaries; the webhook body has its own incident type, so a new incident field reaches receivers only when added to it (ADR-0018); every value is escaped for Slack's mrkdwn, and email headers are single lines, so a monitor name or an error cannot add markup, mentions or headers. Email goes only to the one SMTP server from the environment, with STARTTLS by default; its password is never logged, and SMTP 5xx replies are not retried.- Every `/api/v1` request is authenticated with an API key (`Authorization: Bearer`) and each route states the role it needs, `admin` or `viewer` (ADR-0006). Health checks, the public status page and the metrics server stay open; keep the metrics port off public networks. The status page returns only the public names, states and daily availability of monitors marked `public`, and the start and end of their `down` incidents: no IDs, URLs, error messages, locations or summaries; its cache bounds the load anonymous clients can cause. Request logs and spans carry the key ID, never the key.
- Rate limits (ADR-0015): token buckets in each API process, per API key for authenticated requests (20/s, burst 100), per client address for the open status page (5/s, burst 30) and for failed authentication (10 a minute). Past the failure limit a client gets `429` before any key lookup, so guessing keys costs no database queries. `X-Forwarded-For` is believed only from `TRUSTED_PROXIES`; IPv6 clients count by /64. Limits are per process: N API instances allow N times as much. Health checks and the metrics server are not limited.

## 8. Deployment topology

### Local development
- API and worker run on host via `go run`.
- PostgreSQL runs in Docker Compose.
- Prometheus can be added when metrics instrumentation lands.

### First production deployment
- API container.
- Worker container.
- Managed or containerized PostgreSQL with backups.
- Reverse proxy/TLS.
- Prometheus + Grafana as optional monitoring stack.

## 9. Evolution strategy

Extract services only when scaling, ownership, fault isolation, or deployment requirements justify the operational cost. Likely candidates: probe execution fleet, notification delivery, and analytics ingestion.
