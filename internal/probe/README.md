# Probe

HTTP probe execution belongs here. Treat URL validation and SSRF protections as mandatory before exposing this feature publicly.

## Error messages

A failed probe stores a short `error_message` with its result, for example `HTTP request failed: context deadline exceeded`. Messages never contain the monitor URL: `net/http` errors quote the full URL, query string included, so the probe strips it (`withoutURL`). Otherwise a token in the query string would be copied into every failed result and remain in the history after the URL is changed to rotate it. URLs with credentials (`user:pass@`) are rejected before any request.

## Method and headers

A check uses the monitor's `Method`, `GET` or `HEAD`, and sends its `Headers` after the defaults, so a `User-Agent` among them replaces `API-Observatory/1.0` (ADR-0021). The headers were validated when saved: names the transport owns and `Accept-Encoding` are refused, and values cannot carry line breaks, so no error message can contain one. Redirects are not followed, so headers only reach the monitor's own URL.

## Response assertions

A check passes when the status code is in the monitor's `ExpectedStatusCodes` (empty: 200–399) and, when `BodyContains` is set, the first 64 KiB of the body contain that text, byte for byte (ADR-0019). The steps run in that order and the first failure names the error. Only with a body assertion is the body kept, in memory, for the comparison; otherwise it is discarded as before. A failure message never quotes the body or the expected text: messages are stored with the result and copied into incidents, notifications and AI summaries. The probe sends `Accept-Encoding: identity` and does not decompress, so a server that compresses anyway will not match a text check.

## Certificate expiry

A check that gets a response over TLS records `TLSExpiresAt` (ADR-0017): per verified chain the earliest `NotAfter`, leaving out the root, which each client takes from its own trust store; with several chains (cross-signed intermediates) the latest of those. A failed handshake, an expired certificate included, records none: the check fails as before. Tests verify against their own roots through `SafeHTTP.rootCAs`; production uses the system roots.

## Reuse for webhooks

`SafeHTTP` holds the SSRF protection (URL validation, public addresses only, dialing the validated IP, no redirects, no proxy). `HTTPProbe` embeds it, and webhook delivery (`internal/notify`) uses the same `Client` method, so both paths share one implementation.
