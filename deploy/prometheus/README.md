# Prometheus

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
