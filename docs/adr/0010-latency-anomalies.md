# ADR-0010: Latency anomaly alerts

- Status: Accepted
- Date: 2026-12-11

Decided with the project owner: latency only, compared with a robust 7-day baseline, and an anomaly is an incident with notifications.

## Context

M6 lists anomaly detection (PRD: detect degradation before an outage). Failures are already covered: `down` incidents (ADR-0004) and SLO burn rates (ADR-0009). What nothing catches is an endpoint that still answers, but five times slower than usual: no check fails, no budget burns.

Constraints from the existing system:

- Probe results stay in PostgreSQL for at least 7 days (ADR-0005); 30 by default.
- The burn-rate loop (ADR-0009) already evaluates rules once a minute in one worker, and opens incidents of a kind with their notifications. A new rule should reuse it, not add a third path.
- Latency is skewed: a few slow checks are normal. Mean and standard deviation are pulled by them; median and MAD are not.
- Several thousand monitors × a week of checks is millions of rows: the baseline cannot be recomputed every minute.

## Decision

### 1. Baseline: median and MAD over 7 days, refreshed hourly

For each enabled monitor with alerts, from its **successful** checks between 7 days and 1 hour ago:

- `median_ms`: the median latency;
- `mad_ms`: the median absolute deviation from it. σ = 1.4826 × MAD estimates the standard deviation for normal data, ignoring outliers.

The last hour is left out, so an anomaly in progress does not pull the baseline towards itself. A baseline needs **at least 100 checks**; with fewer (a new or rarely checked monitor) there is no anomaly detection.

Baselines are stored in a table `latency_baselines` (`monitor_id`, `median_ms`, `mad_ms`, `sample_count`, `computed_at`), recomputed **once an hour** by one query for all monitors. A baseline older than 3 hours is not used.

### 2. Rule: the recent median against the baseline

The recent window is the last **15 minutes**, stretched to 5 check intervals and capped at 1 hour; it needs **at least 5 successful checks**. So monitors checked less often than every 12 minutes are not covered.

With `m` the recent median and `b`, `σ` from the baseline, an anomaly **opens** when all hold:

- `m ≥ b + 6σ`: far outside the usual spread;
- `m ≥ 1.5 × b`: a real slowdown, not noise around a very stable endpoint (where σ is near 0);
- `m ≥ b + 100 ms`: large enough to matter to someone.

It **resolves** when the recent median falls back below any of the halved bounds (`b + 3σ`, `1.25 × b`, `b + 50 ms`). The gap between opening and resolving keeps an alert from flapping around one threshold. It also resolves when the monitor is paused (no recent checks), loses its alerts or its baseline.

Failed checks are left out of both: a timeout is a failure for the other rules, not a latency.

### 3. An incident kind, evaluated with the burn rates

- `incidents.kind` gains `latency_anomaly`; one open per monitor, like the other kinds.
- `failure_count` is the number of recent checks the decision used; `last_error` describes it, e.g. `median latency 850 ms over 15m, usual 120 ms (σ 14 ms)`.
- Notifications as for every incident: `opened` and `resolved` to every enabled channel.
- The worker's rule loop (ADR-0009) runs the anomaly rule in the same round, after the burn rates, and refreshes baselines when they are an hour old. Opening and resolving reuse the transaction that locks the monitor row.

### 4. API, dashboard, observability

- `kind=latency_anomaly` in the incident API and its filter; the OpenAPI enum grows.
- The dashboard labels it "Latency anomaly". The monitor is **not** marked Down; while an anomaly is open, a notice above the latency chart shows its description (current against usual median).
- Metrics: the incident counter gets the new kind; baseline refreshes are counted with their duration.

## Delivery plan

One reviewed commit: migration `00009` (`latency_baselines`, the new kind), baseline refresh, the rule, API and OpenAPI, dashboard, docs.

## Consequences

- No new infrastructure; the hourly baseline query is the new cost, measured during review.
- Receivers see a fourth `kind`.
- Gradual slowdowns over days move the baseline with them and are not reported; weekly or daily cycles are not modelled. Comparing with the same hour of past weeks is a later step that needs 4 weeks of retention.
- Monitors checked rarely, or younger than about 100 checks, get no anomaly alerts.
