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

## Health endpoints

| Method | Endpoint | Description |
|---|---|---|
| GET | `/healthz` | Liveness check |
| GET | `/readyz` | Readiness check |
