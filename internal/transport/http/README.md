# HTTP transport

The HTTP transport layer contains routing, handlers, request validation, and response mapping.

## Middleware order

`Trace(RequestLogger(Instrument(mux)))`, as wired in `cmd/api`:

- `Trace` is outermost: it starts the request span, so the logger can add `trace_id`.
- `Instrument` wraps the mux directly: it reads the matched route (`r.Pattern`) for metric labels and the span name.

## Request ID and logging

`RequestLogger` wraps the router:

- Every response carries an `X-Request-ID` header. A client-supplied `X-Request-ID` is reused if it has 1–64 characters from `A-Z a-z 0-9 . _ -`; otherwise a random ID is generated.
- One `http request` record is logged per request with `request_id`, `method`, `path`, `route`, `status`, `duration_ms` and `bytes`. Query strings and headers are not logged. `/healthz` and `/readyz` are logged at debug level.
- Handlers get the request-scoped logger with `LoggerFromContext`. A `500` response logs the underlying error with the same `request_id`; the client only receives a generic message.

## Metrics

`Instrument` wraps the ServeMux and records `observatory_http_requests_total`, `observatory_http_request_duration_seconds` and `observatory_http_requests_in_flight`, labelled by method, route pattern and status code (see `docs/ARCHITECTURE.md`, "Metrics"). It must wrap the mux directly, because the route label is the pattern the mux sets on the request. Metrics are served on the separate `METRICS_ADDR` port, not by this router.

## Errors from repositories

Handlers depend on domain errors only, never on storage errors. A repository returns `domain.ErrNotFound` (possibly wrapped) for a missing monitor, and handlers map it to `404 Not Found` with `errors.Is`. Any other error becomes a logged `500`.

## Monitor endpoints

| Method | Endpoint | Description |
|---|---|---|
| POST | `/api/v1/monitors` | Create a monitor |
| GET | `/api/v1/monitors` | List monitors |
| GET | `/api/v1/monitors/{id}` | Get a monitor |
| PUT | `/api/v1/monitors/{id}` | Update a monitor |
| DELETE | `/api/v1/monitors/{id}` | Delete a monitor |

## Probe result endpoints

| Method | Endpoint | Description |
|---|---|---|
| GET | `/api/v1/monitors/{id}/results` | Get monitoring history for a monitor |

### Monitoring history

Retrieves probe results for a specific monitor, ordered from newest to oldest.

**Query parameters:**

| Parameter | Default | Constraints | Description |
|---|---:|---|---|
| `limit` | 20 | 1-100 | Maximum number of results |
| `offset` | 0 | 0 or greater | Number of results to skip |

**Example request:**

```http
GET /api/v1/monitors/{id}/results?limit=10&offset=0
```

**Example response:**

```json
{
  "data": [
    {
      "id": "uuid",
      "monitor_id": "uuid",
      "status": "success",
      "status_code": 200,
      "latency_ms": 143,
      "checked_at": "2026-12-02T00:00:00Z",
      "location": "default",
      "maintenance": false
    }
  ],
  "limit": 10,
  "offset": 0
}
```

`maintenance` is true for a check made in a maintenance window of its monitor (ADR-0016): set when the check is recorded and never recomputed.

Notification channels have `tags` (ADR-0024), validated like monitor tags; omitted on update they are kept, and `[]` or `null` clears them, so the channel receives every incident again. The routing itself is in the queries that queue notifications, not here; the test endpoint ignores tags.

`POST /api/v1/incidents/{id}/acknowledge` (admin) records the key that took an open incident and stops its reminders (ADR-0023); a second call returns it unchanged and a resolved incident is a `409`. Only the first acknowledgement is audited, as `incident.acknowledge`. Monitors have `reminder_minutes`, 0 or 15 to 1440, kept when omitted on update like the alert fields.

Monitors have `tags` and `status_group` (ADR-0022). Tags are validated by `domain.NormalizeTags` and returned sorted; `GET /api/v1/monitors?tag=a&tag=b` returns the monitors with every tag, and an invalid tag is a `400`, since it can never match. `GET /api/v1/monitor-tags` lists the tags in use with their counts. Only the group reaches the public status page.

Monitors have `method` (`GET` or `HEAD`, which cannot be combined with `body_contains`) and `headers` (ADR-0021). Header values are write-only: responses list `{"name": ...}` only, as `domain.RequestHeader` never serializes its value. On update an omitted `headers` keeps them all; a list replaces them, and an entry without `value` keeps the stored value of that name; `[]` or `null` removes all. The audit log lists `headers` when names changed or any value was sent.

A failed check's `error_message` names the failed assertion (ADR-0019): `unexpected HTTP status code: 201 (expected 200, 204)` or `response body does not contain the expected text`, never the body.

`tls_expires_at` (absent for `http` URLs and checks without a response) is the earliest expiry in the TLS certificate chain the response came over, leaving out the root (ADR-0017).

An existing monitor without probe results returns `200 OK` with an empty `data` array.

**Error responses:**

- `400 Bad Request` - invalid monitor ID or pagination parameters.
- `404 Not Found` - monitor does not exist.
- `500 Internal Server Error` - failed to retrieve monitor or probe results.


## Analytics endpoints

| Method | Endpoint | Description |
|---|---|---|
| GET | `/api/v1/monitors/{id}/analytics` | Get aggregated monitoring metrics and time-series analytics |

### Monitor analytics

Retrieves aggregated metrics, availability timeline, and latency timeline for a specific monitor within a requested time range.

**Query parameters:**

| Parameter | Default | Constraints | Description |
|---|---|---|---|
| `from` | 24 hours ago | RFC3339 timestamp | Start of the analytics period |
| `to` | Current time | RFC3339 timestamp | End of the analytics period |
| `bucket` | `5m` | `1m`-`24h` | Time interval used to group timeline data |

Both `from` and `to` must be provided together. If omitted, the endpoint uses the last 24 hours.

The requested time range must not exceed 7 days. The period must have `from` earlier than `to`, and the request must not generate more than 1000 buckets.

**Example request:**

```http
GET /api/v1/monitors/{id}/analytics?from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z&bucket=5m
```

**Response structure:**

| Field | Description |
|---|---|
| `metrics` | Aggregated monitoring statistics, including total, successful and failed checks, success rate, and latency statistics |
| `availability_timeline` | Availability statistics grouped by time bucket |
| `latency_timeline` | Latency statistics grouped by time bucket |
| `bucket` | Normalized bucket duration |

Each availability bucket contains total, successful, and failed checks, and availability rate.

The check counts, the success rate and the availability timeline leave out checks made in maintenance windows (ADR-0016); the latency statistics include them.

Each latency bucket contains sample count, average, minimum, maximum, and percentile latency values (P50, P95, P99).

**Error responses:**

- `400 Bad Request` - invalid monitor ID, timestamps, bucket size, or analytics range.
- `404 Not Found` - monitor does not exist.
- `500 Internal Server Error` - failed to retrieve monitor or analytics data.


## Maintenance window endpoints

Maintenance windows (ADR-0016): while one covers a monitor, no incident opens for it and its checks are left out of availability and the SLO.

| Method | Endpoint | Role | Description |
|---|---|---|---|
| GET | `/api/v1/maintenance-windows` | viewer | List windows, latest start first; `state=active\|upcoming\|past`, `monitor_id`, `limit`, `offset` |
| POST | `/api/v1/maintenance-windows` | admin | Create a window |
| GET | `/api/v1/maintenance-windows/{id}` | viewer | Get a window |
| PUT | `/api/v1/maintenance-windows/{id}` | admin | Replace a window |
| DELETE | `/api/v1/maintenance-windows/{id}` | admin | Delete a window |

The body of POST and PUT has `title` (1–100 characters, public on the status page for windows covering a public monitor), `starts_at`, `ends_at` (RFC 3339, stored in UTC) and `monitor_ids` (1–1000 existing monitors). A window is at most 7 days long; it may already have started but not ended. An ended window cannot change (`409 Conflict`); to end one early, set `ends_at` to now or delete it. Responses add `id`, `state` (`upcoming`, `active` or `ended`, computed when read), `created_at` and `updated_at`.

## Audit log

| Method | Endpoint | Role | Description |
|---|---|---|---|
| GET | `/api/v1/audit-events` | admin | List configuration changes, newest first; `target_type`, `target_id`, `actor_key_id`, `action`, `since`, `until` (RFC 3339), `limit` (1–200, default 50), `offset` |

The monitor, notification channel, maintenance window and API key handlers record each successful create, update and delete through `Auditor` (ADR-0020): the action, the key and its name, the target and its name, and for updates the names of the fields whose API representation changed (server-set timestamps and computed fields left out; a channel's `secret` when a new one was given). Values are never recorded. A delete reads the target first, for its name. The event is written after the change with its own 5 s deadline, not the request's; a failed write is logged and counted in `observatory_api_audit_write_failures_total`, and the response is unchanged. Refused requests are not recorded.

## Health endpoints

| Method | Endpoint | Description |
|---|---|---|
| GET | `/healthz` | Liveness check |
| GET | `/readyz` | Readiness check |

- `/healthz` returns `200 {"status":"ok"}` while the process serves HTTP. It checks no dependencies on purpose: a failed liveness check makes an orchestrator restart the process, which would not fix an unavailable database.
- `/readyz` returns `200 {"status":"ready"}` only if PostgreSQL answers a ping within 2 s, otherwise `503 {"status":"not_ready"}`. Failures are logged at warn level with the cause; the response never contains it. Use it to decide whether to route traffic to the instance.
- Both are logged at debug level by the request logger.
