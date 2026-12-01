# HTTP transport

The HTTP transport layer contains routing, handlers, request validation, and response mapping.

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
      "checked_at": "2026-12-02T00:00:00Z"
    }
  ],
  "limit": 10,
  "offset": 0
}
```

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

Each latency bucket contains sample count, average, minimum, maximum, and percentile latency values (P50, P95, P99).

**Error responses:**

- `400 Bad Request` - invalid monitor ID, timestamps, bucket size, or analytics range.
- `404 Not Found` - monitor does not exist.
- `500 Internal Server Error` - failed to retrieve monitor or analytics data.


## Health endpoints

| Method | Endpoint | Description |
|---|---|---|
| GET | `/healthz` | Liveness check |
| GET | `/readyz` | Readiness check |
