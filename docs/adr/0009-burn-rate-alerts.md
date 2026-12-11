# ADR-0009: Burn-rate alerts for availability SLOs

- Status: Accepted
- Date: 2026-12-11

Decided with the project owner: two fixed alert levels from the Google SRE Workbook, burn-rate alerts are incidents with a kind, and the worker evaluates them once a minute.

## Context

ADR-0008 added availability SLOs and reports burn rates, but nobody is told when the budget burns. The existing alert (ADR-0004) opens an incident after N consecutive failures: it catches an outage, not a monitor that fails one check in twenty for hours, which can spend a month's budget in a day without ever failing three times in a row.

Constraints from the existing system:

- Incidents, channels and the outbox already deliver signed, retried webhooks (ADR-0004). A new alert should reuse them, not build a second path.
- Saving a probe result is a transaction with a row lock. Counting windows there would add work to every check.
- Several workers run at once; PostgreSQL is the only coordination (ADR-0002).
- Monitors are checked every 30 s to 24 h. A window that holds one or two checks gives burn rates of hundreds from a single failure.

## Decision

### 1. Two fixed levels, each with a long and a short window

From the SRE Workbook ("multiwindow, multi-burn-rate alerts"), for the 28-day window of ADR-0008:

| Level | Long window | Short window | Burn rate | Budget spent in the long window |
|---|---|---|---|---|
| fast | 1 h | 5 min | ≥ 14.4 | 2% |
| slow | 6 h | 30 min | ≥ 6 | 5% |

A level fires when **both** windows burn at or above its rate. The long window shows the burn is significant; the short one shows it is still happening, so the alert resolves soon after the problem stops instead of an hour later.

Two guards against small samples:

- The short window is **at least 3 × the monitor's interval** (capped at the long window), so it holds about three checks: a monitor checked every 10 minutes uses 30 minutes, not 5.
- A level needs **at least 3 failed checks in its long window**. One failed hourly check is not an alert.

There are no per-monitor settings. The levels apply to every monitor with an `slo_target` and `alerts_enabled`.

### 2. Incidents get a kind

`incidents.kind`: `down` (the ADR-0004 rule; every existing incident), `slo_burn_fast` or `slo_burn_slow`. Each level is its own kind, so a fast burn opens its own incident even while a slow one is open, and each resolves on its own; no escalation logic.

- The partial unique index becomes **one open incident per monitor and kind**.
- For burn incidents `failure_count` is the failed checks in the long window when it opened, and `last_error` describes the burn, e.g. `burn rate ×16.2 over 1h, ×20.0 over 5m (SLO 99.9%)`.
- Notifications are unchanged: `opened` and `resolved` events through every enabled channel. The webhook's incident object carries `kind`.

### 3. Evaluation: a worker loop once a minute

A burn-rate loop in the worker, like retention (ADR-0005):

1. Takes a PostgreSQL advisory lock (`pg_try_advisory_lock`) so one worker evaluates at a time; the others skip the round.
2. Counts the checks of every monitor with an SLO, or with an open burn incident, in one query over the last 6 hours.
3. For each monitor whose state changes, one transaction locks the monitor row, opens or resolves the incident and writes its notifications, as the result transaction does.

A burn incident resolves when its level no longer fires because the short window is below the rate. It also resolves when the monitor loses its SLO, has alerts turned off, or has no checks in the short window (paused): nothing is burning then. `down` incidents keep their ADR-0004 behaviour.

A minute of delay is small next to a 5-minute short window. Evaluating in the result transaction was rejected: it puts a window count in every probe, for alerts that only a few monitors have.

### 4. API, dashboard and observability

- `Incident` gains `kind` (additive). `GET /api/v1/incidents` and `GET /api/v1/monitors/{id}/incidents` gain an optional `kind` filter.
- The dashboard labels burn incidents ("SLO burn, fast") and marks a monitor **Down only for `down` incidents**; an open burn incident shows on the SLO card instead.
- Metrics: incidents opened and resolved get a `kind` label (three values, ADR-0003 allows it); evaluation runs and duration. Logs and spans carry the monitor and incident IDs.

## Delivery plan

One reviewed commit: migration `00008` (`kind`, the new index), domain and repository changes, the worker loop, API filter, OpenAPI, dashboard, docs.

## Consequences

- Burn-rate alerting adds no infrastructure, and probing does not get slower.
- Receivers that treat every incident as an outage need to read `kind`; old receivers keep working, since the payload only gains a field.
- "At most one open incident per monitor" becomes "per monitor and kind" in the API documentation.
- Monitors checked rarely alert late or not at all: the minimum failed checks and the stretched short window trade sensitivity for fewer false alerts. Hourly checks cannot meet a fast-burn alert's 1-hour window.
- Per-monitor levels, latency SLO alerts and routing burn alerts to different channels fit later without changing the tables.
