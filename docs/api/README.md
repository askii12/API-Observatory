# API contracts

The HTTP API is versioned under `/api/v1` and specified in [`openapi.yaml`](openapi.yaml) (OpenAPI 3.1). The specification describes the API as implemented; change both together.

Conventions (details in the specification):

- JSON request and response bodies; request bodies are limited to 1 MiB and unknown fields are rejected.
- Timestamps in RFC 3339 format, always in UTC (`Z`) in responses; request parameters may carry any offset.
- UUID resource identifiers.
- Errors: `{"error": "<message>"}`. The message is for people, not for parsing.
- Every response carries `X-Request-ID`, echoed from the request or generated.
- Probe results are paginated with `limit` and `offset`; the monitor list is not paginated yet.
- No authentication yet (planned for M5).

## Keeping the specification in sync

`cmd/api/openapi_test.go` fails when a route is missing from the specification, or a documented operation does not reach the route of the same pattern. It does not check request or response bodies: review those by hand when a handler changes.

Lint the specification after editing it (configuration in [`redocly.yaml`](redocly.yaml)):

```powershell
docker run --rm -v "${PWD}/docs/api:/spec:ro" -w /spec redocly/cli:2.89.0 lint openapi.yaml
```

## Known gaps

- Error responses have no machine-readable code. Adding a `code` field next to `error` would not break existing clients.
