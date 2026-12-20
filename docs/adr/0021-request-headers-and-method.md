# ADR-0021: Request headers and method

- Status: Accepted
- Date: 2026-12-20

Decided with the project owner:
- Methods `GET` and `HEAD` only.
- Header values are write-only: the API and dashboard show only header names.
- Values are stored in PostgreSQL as is, like notification channel secrets (ADR-0004).

## Context

Every check is a `GET` with a fixed `User-Agent` and `Accept-Encoding: identity` (ADR-0019). Two kinds of endpoint cannot be checked that way:
- endpoints that require credentials, such as an `Authorization` header or an API key header;
- endpoints that expect a particular header, such as `Accept: application/json`, a tenant ID or a version header.

Some services also answer a health check cheaper with `HEAD`.

Header values are often credentials. Monitors are readable by `viewer` keys, and they appear in the audit log (ADR-0020). Probe errors are stored with each result and copied into incidents, notifications and AI summaries.

## Decision

### 1. Method

A monitor has `method`, `GET` (the default) or `HEAD`. Nothing that sends a body or can change state is offered: the observatory only reads.

- **`HEAD` with `body_contains` is rejected** (`400`): a `HEAD` response has no body to search.
- Status assertions, latency and TLS expiry work as for `GET`.

### 2. Headers

A monitor has up to 10 headers, each a name and a value.

| Rule | Limit |
| --- | --- |
| Name | An HTTP token (RFC 9110), at most 64 bytes, unique case-insensitively |
| Value | 1–1024 bytes, visible ASCII and spaces, no leading or trailing space |

The API stores names in canonical form (`x-api-key` becomes `X-Api-Key`).

Some names are refused because the probe or the transport owns them:
- `Host`, `Content-Length`, `Transfer-Encoding`, `Connection`, `Keep-Alive`, `Upgrade`, `TE`, `Trailer`, `Proxy-Authorization`, `Proxy-Connection`;
- `Accept-Encoding`: the body check needs the body as sent (ADR-0019).

`User-Agent` may be set and replaces the default.

The probe never follows redirects, so headers only ever go to the monitor's own URL.

### 3. Write-only values

- **Responses list names only:** `"headers": [{"name": "Authorization"}]`. This applies to viewers and admins alike, and to the dashboard.
- **On create**, every header needs a value.
- **On update:**
  - an omitted `headers` keeps all headers;
  - a given list replaces them; `[]` or `null` removes all;
  - in a given list, an entry without `value` keeps the stored value of a header with that name. An unknown name without a value is rejected.

  So an admin can add or remove one header without retyping the others' secrets.
- **The audit log** lists `headers` when the names changed or any value was given. It never shows names of individual headers or values.
- **Values never appear in a probe error, a log or a trace span.** Errors that could carry a value, such as an invalid header, cannot happen after validation. The probe reports them without the header.

### 4. Storage

Column `monitors.headers JSONB NOT NULL DEFAULT '[]'`, an array of `{name, value}`. Values are stored as is, as channel secrets are. Protecting them is a matter of database access and backups. Encryption with a key from the environment was considered (see "Alternatives").

The scheduler's claim reads the headers with the monitor, so the worker needs no extra query.

### 5. Probe

The probe sets the method and then the monitor's headers. `User-Agent` and `Accept-Encoding: identity` are set first; a monitor's `User-Agent` replaces the default.

## Delivery plan

One change:
- migration `00018`;
- domain validation;
- the probe;
- repository and scheduler;
- API with write-only values;
- the audit field;
- OpenAPI;
- the dashboard form (method; headers with "keep current value" for stored ones);
- the monitor page (method and header names);
- docs.

## Consequences

- **Authenticated endpoints can be monitored.** The credentials sit in the database next to the channel secrets, with the same protection.
- **Viewers see that a monitor sends `Authorization`, not what it sends.**
- **Rotating a credential** is one update with that header's new value.
- **`HEAD` checks transfer no body,** but cannot use a body assertion.

## Alternatives considered

- **`POST` with a body** for GraphQL and RPC health endpoints. Each check could change state on the monitored service, and a body may hold credentials too. It can come later behind the same write-only rules.
- **A `secret` flag per header,** showing non-secret values. More useful for `Accept` and the like, but a header marked wrong leaks its value to every viewer, and the audit log would need to tell the two apart.
- **Encrypting values with a key from the environment.** It protects a leaked backup, but needs a new required setting for the API and worker, key rotation, and a plan for a lost key. The channel secrets would need it too, so it belongs in its own decision for all stored secrets.
