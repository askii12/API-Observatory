# Prometheus and Jaeger

[`prometheus.yml`](prometheus.yml) scrapes the platform metrics of the Compose stack (see `docs/ARCHITECTURE.md`, "Metrics"):

| Job | Target | Discovery |
|---|---|---|
| `api` | `api:9101/metrics` | static |
| `worker` | every worker replica on port `9102` | DNS (`dns_sd_configs`) |

Docker's DNS returns one address per replica for a service name, so DNS discovery finds all workers after `--scale worker=N`; a static target would reach only one.

## Run

```powershell
docker compose --profile app --profile monitoring up -d --build
```

Open `http://localhost:9090`. **Status → Target health** should show the API and each worker as `UP`. Example queries:

- `rate(observatory_http_requests_total[5m])` — API request rate by route and status code
- `sum by (result) (rate(observatory_worker_probes_total[5m]))` — probe outcomes
- `time() - observatory_worker_last_poll_timestamp_seconds` — seconds since each worker last polled

Prometheus data persists in the `observatory-prometheus-data` volume. Check the configuration after editing it:

```powershell
docker run --rm -v "${PWD}/deploy/prometheus:/cfg:ro" --entrypoint promtool prom/prometheus:v3.16.0 check config /cfg/prometheus.yml
```

Alerting rules and dashboards are not included yet.

## Traces

The `monitoring` profile also starts Jaeger (`jaegertracing/jaeger:2.23.0`), which receives OTLP traces on the Compose network and keeps them in memory: they are lost when the container restarts.

The API and worker export traces only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set; Compose passes it through from the shell, empty by default. To enable tracing:

```powershell
$env:OTEL_EXPORTER_OTLP_ENDPOINT = "http://jaeger:4318"
docker compose --profile app --profile monitoring up -d --build
```

Open `http://localhost:16686` and pick the service `api-observatory-api` or `api-observatory-worker`. Each API request and each processed monitor is one trace; database queries appear as child spans. A log line's `trace_id` finds its trace (search by Trace ID).

Remove the variable afterwards (`Remove-Item Env:OTEL_EXPORTER_OTLP_ENDPOINT`), or later `up` runs keep exporting to a Jaeger that may not be running (harmless: export failures are logged as warnings).
