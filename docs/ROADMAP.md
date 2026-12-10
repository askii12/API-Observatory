# Roadmap

Status as of 2026-12-10: M0–M3 are done except the OpenAPI contract (M1). Notes in italics record where the implementation differs from the item's wording.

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
- [ ] Add HTTP handlers and OpenAPI contract — *handlers done; the OpenAPI specification is not written yet. `docs/api/README.md` describes an error envelope `{"error":{"code","message"}}`, while the API returns `{"error":"message"}`: the specification has to settle this*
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
- [ ] Alert rules
- [ ] Incident lifecycle
- [ ] Notification abstraction
- [ ] Webhook delivery and retry policy

## M5 — User experience
- [ ] React + TypeScript dashboard
- [ ] Availability and latency charts — *the analytics API (`/api/v1/monitors/{id}/analytics`) already returns the timelines*
- [ ] Monitor detail and history views
- [ ] Authentication and RBAC

## M6 — Advanced capabilities
- [ ] Multi-location probes
- [ ] SLO and error-budget views
- [ ] Anomaly detection
- [ ] AI-assisted incident summaries
