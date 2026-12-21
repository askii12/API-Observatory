# Roadmap

Status as of 2026-12-13: M0–M7 are done. Notes in italics record where the implementation differs from the item's wording.

## M0 — Foundation
- [x] Confirm repository baseline and Go version — *`go.mod` requires Go 1.26; CI and Docker build with Go 1.27*
- [x] Create repository structure
- [x] Add config loading and `.env.example`
- [x] Add API entry point and `/healthz`
- [x] Add Docker Compose PostgreSQL
- [x] Add Makefile and CI
- [x] Add initial architecture and product docs

## M1 — Monitor management
- [x] Define domain entities and validation
- [x] Add PostgreSQL migrations
- [x] Implement repository
- [x] Implement create/list/get/update/delete use cases — *in the HTTP handlers over the repository; no separate service layer, as the logic is still thin*
- [x] Add HTTP handlers and OpenAPI contract — *`docs/api/openapi.yaml` describes the API as implemented, errors included (`{"error":"message"}`); a test keeps its paths in sync with the router*
- [x] Add unit and integration tests

## M2 — Probe execution
- [x] Implement safe HTTP probe runner
- [x] Add timeout, redirect, DNS/IP protections — *redirects are not followed: the probe reports the 3xx response*
- [x] Persist probe results
- [x] Add worker process and bounded concurrency
- [x] Add due-monitor claiming and crash recovery — *leases with `FOR UPDATE SKIP LOCKED`; an expired lease makes the monitor claimable again*
- [x] Add tests using local test servers

## M3 — Reliability and observability
- [x] Structured logging and request IDs
- [x] Prometheus metrics
- [x] OpenTelemetry traces
- [x] Graceful shutdown
- [x] Load tests and profiling — *baseline and findings in `docs/PERFORMANCE.md`*

## M4 — Alerts
- [x] Alert rules — *consecutive failures/recoveries per monitor (ADR-0004)*
- [x] Incident lifecycle — *opened and resolved in the probe result transaction; `/api/v1/incidents`*
- [x] Notification abstraction — *channels and a transactional outbox*
- [x] Webhook delivery and retry policy — *signed (HMAC-SHA256), SSRF-protected, at-least-once with backoff*

## M5 — User experience
- [x] React + TypeScript dashboard — *own nginx container (ADR-0007); admins manage monitors and notification channels, maintenance windows and API keys, and read the audit log*
- [x] Availability and latency charts — *plain SVG over the analytics API, 24 h and 7 d*
- [x] Monitor detail and history views
- [x] Authentication and RBAC — *API keys with `admin` and `viewer` roles (ADR-0006); user accounts and dashboard login come with the dashboard*

## M6 — Advanced capabilities
- [x] Multi-location probes — *every location checks every monitor; `down` needs a majority of active locations (ADR-0011)*
- [x] SLO and error-budget views — *availability over a rolling 28 days, burn rates for 1 h–72 h, shown on the monitor page (ADR-0008); burn-rate alerts as incidents, fast and slow levels (ADR-0009)*
- [x] Anomaly detection — *latency against a 7-day median and MAD baseline, as `latency_anomaly` incidents (ADR-0010)*
- [x] AI-assisted incident summaries — *on request by an admin, written by the Claude API from aggregates of the incident's checks, never the monitor URL; off unless enabled (ADR-0012)*

## M7 — Sharing status
- [x] Public status page — *monitors marked `public`, 90 days of daily availability and recent `down` incidents at `/status`, without a key (ADR-0013)*
- [x] Slack and email channels — *Slack incoming webhooks and plain-text email through one SMTP server from the environment, beside signed webhooks; the same content, never the monitor URL (ADR-0014)*
- [x] API rate limiting — *token buckets in each API process: per API key, and per client address for the status page and failed authentication; `X-Forwarded-For` only from trusted proxies (ADR-0015)*
- [x] Maintenance windows — *one-off windows of up to 7 days over chosen monitors: no incident opens, and their checks, marked when recorded, are left out of availability and the SLO; shown on the status page for public monitors (ADR-0016)*
- [x] TLS certificate expiry — *each `https` check records the earliest expiry in its certificate chain; a `tls_expiry` incident opens within a per-monitor threshold, 14 days by default (ADR-0017)*
- [x] Response assertions — *expected status codes per monitor and a required substring in the first 64 KiB of the body; a failed check never stores the body (ADR-0019)*
- [x] Audit log — *who changed which monitor, channel, maintenance window or API key, and when, with the names of the changed fields but never their values; kept 365 days, admin only (ADR-0020)*
- [x] Request headers and method — *`GET` or `HEAD` and up to 10 headers per monitor, such as `Authorization`; values are write-only and kept on update unless replaced (ADR-0021)*
- [x] Monitor tags and groups — *up to 10 internal tags per monitor to filter the list (`?tag=` must all match) and a status page group that arranges public monitors under headings; tags never reach the status page (ADR-0022)*
- [x] Incident reminders and acknowledgement — *a `down` incident's notification repeats every `reminder_minutes` (off by default) until an admin acknowledges it or it resolves; acknowledgements are shown in the dashboard and the audit log (ADR-0023)*
- [x] Tag-based notification routing — *a channel with tags receives only incidents of monitors that have any of them; a channel without tags still receives every incident (ADR-0024)*
