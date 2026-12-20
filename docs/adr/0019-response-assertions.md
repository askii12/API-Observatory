# ADR-0019: Response assertions

- Status: Accepted
- Date: 2026-12-20

Decided with the project owner:
- The expected status is a list of codes.
- The body check is one substring.
- A failed body check stores no part of the body.

## Context

A check succeeds today on any `2xx` or `3xx` response that arrives in time. That misses common failures:
- **An error page served with `200`**, such as a maintenance page or a proxy's error page. The check passes while users see an error.
- **A health endpoint that reports trouble in its body**, like `{"status":"degraded"}`, with a `200`.
- **A redirect to a login page** after a session layer breaks. Redirects are not followed, so the `302` counts as a success.
- **An endpoint meant to answer with one code.** For example, `204` from a webhook receiver, or `401` from a protected route checked without credentials, to prove the auth layer is up.

The probe already reads up to 64 KiB of the body and discards it (ADR-0002). It sends `Accept-Encoding: identity` and turns transport decompression off, so it sees the bytes the server sent.

## Decision

### 1. Monitor fields

**`expected_status_codes`**
- A list of up to 10 distinct codes from 100 to 599.
- Empty means today's rule: `200`–`399`.
- Stored sorted, as `INTEGER[] NOT NULL DEFAULT '{}'`.

**`body_contains`**
- Text of 1 to 256 characters, or null for no body check.
- Matched exactly, case-sensitive.
- Stored as is, without trimming, so a leading space can be part of the text.
- Kept as `TEXT`, with a database CHECK on its length.

Both are in `Monitor` and in the create and update requests:
- **On create**, omitting them gives the empty list and null.
- **On update**, omitting them keeps the current value, like the alert fields. `[]` and `null` clear them.
- **Existing monitors** get the empty list and null, so nothing about them changes.

The fields are configuration, not secrets: viewers see them like the URL's host. The form says not to put credentials in `body_contains`.

### 2. What the probe checks

The order is fixed. The first failing step decides the error message.

1. **Transport and timeout.** As today.
2. **Status.** The code must be in `expected_status_codes`, or in `200`–`399` when the list is empty. Otherwise the check fails with:
   - `unexpected HTTP status code: 503` when the list is empty, as today;
   - `unexpected HTTP status code: 503 (expected 200, 204)` when it is set.
3. **Body**, when `body_contains` is set. The text must occur in the first 64 KiB of the body. The probe already reads that much and no more. Otherwise:
   - `response body does not contain the expected text` when the text is missing;
   - `read response body: …` when reading failed before 64 KiB or the end of the body, without the URL, like other errors.

A larger body is searched only in its first 64 KiB. The documentation says so.

The bytes are compared as they arrive, so a compressed or non-UTF-8 body is compared raw. A server that compresses despite `Accept-Encoding: identity` will not match a text check. The documentation says so.

`status_code` and `latency_ms` are recorded as today, including when the body check fails. Latency still ends at the response headers, so it means the same thing as before.

### 3. No part of the body is stored

The message on a body failure never quotes the body or the expected text. Error messages are stored with every check, and they end up in:
- incidents' `last_error`;
- webhooks, Slack messages and emails;
- the AI summary prompt (ADR-0012).

A response body can hold anything the target serves, tokens and personal data included.

### 4. Alerting and analytics

A failed assertion is a failed check like any other:
- it counts towards `failure_threshold`, `down` incidents and burn rates;
- it is excluded from availability like any failure;
- maintenance windows apply as usual.

### 5. Dashboard

- **Monitor form:**
  - "Expected status codes", a comma-separated field, empty for any 2xx or 3xx;
  - "Response must contain", with a hint not to use secrets.
- **Monitor page:** shows both settings when they are set.

## Delivery plan

One change:
- migration `00016` with the two columns and their checks;
- domain validation;
- the probe steps, with tests against local servers;
- the repository and scheduler columns;
- API fields and OpenAPI;
- dashboard;
- docs.

## Consequences

- **More precise checks for the same request.** No second request, no larger download.
- **A body check can turn a healthy monitor red.** An admin who sets the wrong text sees failures at once, with a clear message. The text itself is in the monitor settings.
- **Diagnosis needs the endpoint.** Because the body is never stored, seeing what the endpoint returned means requesting it yourself. This is the price of keeping response data out of history and notifications.

## Alternatives considered

- **A single expected code.** Simpler, but "200 or 204" and "any 2xx" plus a body check would need workarounds.
- **`body_not_contains` as well.** Useful for pages that say "error" with a `200`, but most such cases are covered by a positive check of what a healthy page contains. It can be added later without changing these fields.
- **Regular expressions (RE2).** Linear time, so safe, but harder to get right. A pattern is also easier to make match too much, so the check passes when it should not.
- **JSON path assertions.** The most precise for health endpoints, but a larger feature: a query language, types and comparisons. Left for later.
- **Quoting the start of the body in the error.** Easier diagnosis, but it would copy part of the target's response into history, incidents, notifications and AI prompts.
