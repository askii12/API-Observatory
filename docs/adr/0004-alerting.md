# ADR-0004: Alerting with incidents and a transactional outbox

- Status: Accepted
- Date: 2026-12-10

Decided with the project owner: webhook is the first channel, every channel receives every incident, and new monitors alert after 3 consecutive failures and resolve after 1 success.

## Context

M4 adds alerts: a monitor that keeps failing should open an incident and notify someone, and a recovery should resolve it and notify again (PRD: "Alert rules (threshold, consecutive failures, recovery)", "Email/Telegram/webhook notifications"; risk: "False alerts from transient network failures").

Constraints from the existing system:

- Several workers run at once. A monitor is processed by one worker at a time thanks to its lease, but a lease can expire mid-probe (ADR-0002, `docs/ARCHITECTURE.md`), so two results for one monitor can overlap in rare cases.
- PostgreSQL is the only stateful dependency (ADR-0002). No message broker.
- Notification targets are user-supplied URLs: the same SSRF risk as monitor URLs.
- A notification must not be lost if a worker crashes, and an incident must never be opened twice.

## Decision

### 1. Rule: consecutive failures and recoveries

One rule kind for M4: open an incident after **N consecutive failed probes**, resolve it after **M consecutive successful probes**. Consecutive counting filters out a single transient failure, the main source of false alerts. Each monitor has its own thresholds, defaulting to N = 3 and M = 1; alerting can be turned off per monitor.

A latency threshold rule ("p95 above X ms") is deferred: it needs a window definition and is easy to add once incidents exist.

### 2. Evaluation in the worker, in the result's transaction

When the worker saves a probe result, the same transaction:

1. locks the monitor row (`SELECT ... FOR UPDATE`), serializing results of the same monitor even if leases overlapped;
2. inserts the result;
3. updates two counters on the monitor, `consecutive_failures` and `consecutive_successes` (one resets the other);
4. opens or resolves an incident when a threshold is crossed;
5. inserts the notifications for that change (outbox, see 4).

Counters make evaluation O(1); reading the last N results would work too but costs a query per probe. Either all of these happen or none do: a crash cannot leave an incident without its notifications.

Evaluating in the API, or in a separate evaluator loop over new results, was rejected: the worker already holds the monitor and the result, and a separate loop would need its own cursor and claiming.

### 3. Incidents

Table `incidents`: `id`, `monitor_id` (cascade delete), `opened_at`, `resolved_at` (null while open), `failure_count` at opening, `last_error`.

**At most one open incident per monitor is enforced by the database**: a partial unique index on `monitor_id WHERE resolved_at IS NULL`. Even if two transactions slipped past the row lock, the second insert fails instead of creating a duplicate.

Deleting a monitor deletes its incidents and pending notifications. Disabling a monitor leaves an open incident open: nothing probes it, so nothing can resolve it. This is visible in the API and is reconsidered if it confuses users.

### 4. Notifications: transactional outbox

Table `notifications`: `id`, `incident_id`, `channel_id`, `event` (`opened` or `resolved`), `status` (`pending`, `sent`, `failed`), `attempts`, `next_attempt_at`, `last_error`, `created_at`, plus a lease (`lease_owner`, `lease_expires_at`) like monitors.

They are written in the transaction of step 2 and delivered later by a **notifier loop in the worker process**, which claims due rows with `FOR UPDATE SKIP LOCKED`, exactly like monitor claiming. Benefits:

- no notification is lost: it is committed with the incident change;
- a slow or down webhook never slows probing;
- several workers deliver in parallel without sending the same row twice.

Delivery is **at least once**: a worker can crash after the receiver accepted the request but before marking the row sent. Each request carries the notification ID as an idempotency key, so receivers can deduplicate.

Retries use exponential backoff (30 s, 1 m, 5 m, 15 m, 1 h, then hourly) up to 10 attempts over about 6 hours; then the notification is marked `failed` and logged. A 2xx response is success; 4xx except 408 and 429 is permanent and fails at once; everything else is retried.

### 5. Channels: webhook first

Table `notification_channels`: `id`, `name`, `type` (`webhook` in M4), `url`, `secret`, `enabled`. **In M4 every enabled channel receives every incident** of every monitor: one team, one place to be notified. Routing per monitor (a join table) is added when someone needs different recipients for different monitors.

Webhook delivery:

- `POST` with a JSON body: event, incident, monitor (ID and name, **not the URL**, which may hold credentials), timestamps.
- Headers: `X-Observatory-Event`, `X-Observatory-Delivery` (notification ID), and `X-Observatory-Signature`: HMAC-SHA256 of the body with the channel secret, so the receiver can verify the sender.
- The same SSRF protections as probes: public addresses only, no redirects, a strict timeout. The probe's dialer is reused, not copied.
- The secret is write-only in the API: never returned, never logged.

Telegram and email come later as other channel types behind the same outbox; Telegram is an HTTP API, email needs SMTP configuration.

### 6. API

- `GET /api/v1/incidents?status=open|resolved` and `GET /api/v1/monitors/{id}/incidents`, paginated like results.
- Alert settings as monitor fields: `alerts_enabled`, `failure_threshold`, `recovery_threshold` (additive, so existing clients keep working).
- `GET/POST/PUT/DELETE /api/v1/notification-channels`; `POST /api/v1/notification-channels/{id}/test` sends a test event.
- The OpenAPI document grows with each step (`cmd/api/openapi_test.go` enforces the paths).

### 7. Observability

Metrics without monitor labels (ADR-0003): open incidents (gauge), incidents opened and resolved, notification deliveries by outcome, delivery duration, outbox backlog. Spans for the evaluation and each delivery attempt; logs with incident and notification IDs.

## Delivery plan

Each step is one reviewed commit:

1. **Incidents:** migration (counters, thresholds, `incidents`), evaluation in the result transaction, read API. No notifications yet.
2. **Channels and outbox:** `notification_channels`, `notifications`, channel CRUD API, outbox rows written on incident changes.
3. **Delivery:** notifier loop, webhook sender with signing and SSRF protection, retries, test endpoint.
4. **Observability and docs:** metrics, spans, `docs/ARCHITECTURE.md`, roadmap.

## Consequences

- Alerting adds no new infrastructure: PostgreSQL and the existing worker carry it.
- Saving a result becomes a transaction with a row lock instead of one insert; its cost must be checked with `scripts/loadtest`-style measurements of the worker.
- At-least-once delivery shifts deduplication to receivers, which get an idempotency key for it.
- The outbox table grows; sent rows need a retention policy. Probe results have none yet either (ADR-0003), so both are a later step.
- Routing per monitor, more rule kinds and more channel types fit the model without changing the tables above.
