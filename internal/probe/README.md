# Probe

HTTP probe execution belongs here. Treat URL validation and SSRF protections as mandatory before exposing this feature publicly.

## Error messages

A failed probe stores a short `error_message` with its result, for example `HTTP request failed: context deadline exceeded`. Messages never contain the monitor URL: `net/http` errors quote the full URL, query string included, so the probe strips it (`withoutURL`). Otherwise a token in the query string would be copied into every failed result and remain in the history after the URL is changed to rotate it. URLs with credentials (`user:pass@`) are rejected before any request.

## Certificate expiry

A check that gets a response over TLS records `TLSExpiresAt` (ADR-0017): per verified chain the earliest `NotAfter`, leaving out the root, which each client takes from its own trust store; with several chains (cross-signed intermediates) the latest of those. A failed handshake, an expired certificate included, records none: the check fails as before. Tests verify against their own roots through `SafeHTTP.rootCAs`; production uses the system roots.

## Reuse for webhooks

`SafeHTTP` holds the SSRF protection (URL validation, public addresses only, dialing the validated IP, no redirects, no proxy). `HTTPProbe` embeds it, and webhook delivery (`internal/notify`) uses the same `Client` method, so both paths share one implementation.
