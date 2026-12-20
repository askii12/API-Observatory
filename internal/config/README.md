# Config

Loads and validates configuration of `cmd/api` and `cmd/worker` from environment variables. This package is the only place that reads them.

- An empty variable is treated as unset and gets its default.
- Durations use Go syntax: `500ms`, `30s`, `1m`. Durations and counts must be positive.
- All invalid variables are reported together at startup, and the process exits.
- Values of required variables (`DATABASE_URL`) are never included in error messages, because they may contain credentials.
- Worker defaults come from `worker.DefaultConfig`, and the loaded values are checked by `worker.Config.Validate`.

Never commit real secrets. `.env` is ignored by Git; `.env.example` holds only local development values.

## Shared

| Variable | Default | Description |
|---|---|---|
| `DATABASE_URL` | required | PostgreSQL connection string |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `LOG_FORMAT` | `text` | `text` for local development, `json` for containers and log collectors |

## API (`cmd/api`)

| Variable | Default | Description |
|---|---|---|
| `HTTP_ADDR` | `:8080` | Listen address |
| `HTTP_READ_HEADER_TIMEOUT` | `5s` | Time to read request headers |
| `HTTP_READ_TIMEOUT` | `15s` | Time to read the whole request |
| `HTTP_WRITE_TIMEOUT` | `30s` | Time for the handler to write the response; must cover the slowest analytics query |
| `HTTP_IDLE_TIMEOUT` | `60s` | Keep-alive idle connection lifetime |
| `HTTP_SHUTDOWN_TIMEOUT` | `15s` | Time in-flight requests may run after SIGINT/SIGTERM |
| `METRICS_ADDR` | `:9101` | Listen address of the metrics server (`/metrics`, `/healthz`), separate from the public API |
| `PPROF_ENABLED` | `false` | Serve `net/http/pprof` under `/debug/pprof/` on the metrics server; see `docs/ARCHITECTURE.md`, "Profiling" |
| `AI_SUMMARIES_ENABLED` | `false` | Allow `POST /api/v1/incidents/{id}/summary` (ADR-0012). When on, incident aggregates (never monitor URLs) are sent to the Claude API, billed per call; credentials come from `ANTHROPIC_API_KEY`. Off: the endpoint answers 503 |
| `AI_SUMMARY_MODEL` | `claude-opus-5-5` | Claude model that writes summaries |
| `RATE_LIMIT_ENABLED` | `true` | Rate limits on `/api/v1` (ADR-0015); refused requests get `429` with `Retry-After` |
| `RATE_LIMIT_KEY_RPS`, `RATE_LIMIT_KEY_BURST` | `20`, `100` | Requests per second, and burst, per API key |
| `RATE_LIMIT_IP_RPS`, `RATE_LIMIT_IP_BURST` | `5`, `30` | The same per client address, for the open status page |
| `RATE_LIMIT_AUTH_PER_MINUTE`, `RATE_LIMIT_AUTH_BURST` | `10`, `10` | Failed authentications per minute, and burst, per client address; past them even a valid key gets `429` |
| `TRUSTED_PROXIES` | empty | Comma-separated addresses or CIDR ranges of reverse proxies, such as the dashboard's nginx. Only from these is `X-Forwarded-For` read. Too narrow: everyone behind the proxy shares one address; too wide: clients choose their own. Docker Compose trusts the dashboard container (`172.30.0.10`) |

Limits are kept per API process (ADR-0015). Rates may be fractional, bursts are whole numbers of at least 1.

## Worker (`cmd/worker`)

| Variable | Default | Description |
|---|---|---|
| `WORKER_ID` | `<hostname>-<pid>` | Lease owner identity; must be unique per running worker |
| `WORKER_LOCATION` | `default` | Where this worker checks from (ADR-0011): 1–32 lower-case letters, digits or inner hyphens, such as `eu-west`. Every monitor is checked once per location; a `down` incident needs a majority of active locations |
| `WORKER_POLL_INTERVAL` | `5s` | Delay between polls; also the retry delay after a failed probe |
| `WORKER_BATCH_SIZE` | `20` | Maximum monitors claimed per poll (capped by concurrency) |
| `WORKER_CONCURRENCY` | `5` | Maximum probes running at once |
| `WORKER_LEASE_DURATION` | `60s` | Lease length; at least `40s`: the longest probe (monitor timeout up to 30s) plus 10s to save the result. A shorter lease could expire mid-probe and let another worker probe the monitor again |
| `WORKER_SHUTDOWN_TIMEOUT` | `30s` | Time in-flight probes may run after SIGINT/SIGTERM |
| `METRICS_ADDR` | `:9102` | Listen address of the metrics server (`/metrics`, `/healthz`). Two workers on one host need different addresses |
| `PPROF_ENABLED` | `false` | Same as for the API |
| `RETENTION_PROBE_RESULTS` | `720h` (30 days) | How long probe results are kept. `0` keeps them forever; otherwise at least `168h`, the 7-day analytics window (ADR-0005). Keep at least `672h` for SLOs: they look back 28 days (ADR-0008) |
| `RETENTION_NOTIFICATIONS` | `720h` (30 days) | How long sent and failed notifications are kept; pending ones are never deleted. `0` keeps them forever |
| `RETENTION_AUDIT_LOG` | `8760h` (365 days) | How long audit events are kept (ADR-0020). `0` keeps them forever |

`WORKER_CONCURRENCY` should stay below the database pool size (currently 10 connections), since each probe writes its result. The notifier and the pruner use connections too; the pruner holds one for its lock while it runs.

## Slack and email channels (API and worker)

Both processes read these (ADR-0014): the worker delivers notifications, the API sends test events. Webhook and Slack channels need none of them.

| Variable | Default | Description |
|---|---|---|
| `DASHBOARD_URL` | unset | Address of the dashboard, such as `https://observatory.example.com`. Slack and email messages then link to the monitor's page; unset, they carry no link |
| `SMTP_HOST` | unset | SMTP server for email channels. Unset: email is off, every email delivery fails permanently with "SMTP is not configured", and the other `SMTP_*` variables are ignored |
| `SMTP_PORT` | `587` | SMTP port |
| `SMTP_TLS` | `starttls` | `starttls` (upgrade a plain connection, required), `tls` (implicit TLS, usually port 465) or `none` (no encryption: a local test server only, as credentials and messages travel in clear text) |
| `SMTP_USERNAME`, `SMTP_PASSWORD` | unset | PLAIN authentication; set both or neither. The password is never logged or shown in errors |
| `SMTP_FROM` | unset | Sender address, required with `SMTP_HOST`, such as `alerts@example.com` |

## Tracing (API and worker)

Tracing is off unless an OTLP endpoint is set. The OpenTelemetry SDK reads the standard variables itself; the most useful:

| Variable | Default | Description |
|---|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset (tracing off) | OTLP/HTTP collector, e.g. `http://localhost:4318`. Setting it (or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`) enables tracing |
| `OTEL_SERVICE_NAME` | `api-observatory-api` / `api-observatory-worker` | Service name shown in the tracing UI |
| `OTEL_TRACES_SAMPLER` | `parentbased_always_on` | Sampling, e.g. `parentbased_traceidratio` with `OTEL_TRACES_SAMPLER_ARG=0.1` for 10% |

Full list: the OpenTelemetry SDK environment variable specification.
