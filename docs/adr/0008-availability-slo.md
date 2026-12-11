# ADR-0008: Availability SLOs and error budgets per monitor

- Status: Accepted
- Date: 2026-12-11

Decided with the project owner: a rolling 28-day window, availability objectives only, and views only (no burn-rate alerts) in this step.

## Context

M6 lists "SLO and error-budget views". Monitors already record every probe, and the analytics endpoint reports availability over at most 7 days. What is missing is a target ("99.9% of checks succeed") and the questions that follow from it: how much failure is still allowed this period, and how fast it is being used up.

Constraints:

- Probe results are deleted after `RETENTION_PROBE_RESULTS`, 30 days by default, at least 7 days (ADR-0005).
- Prometheus metrics carry no per-monitor labels (ADR-0003), so per-monitor SLO data comes from PostgreSQL through the API, like the other analytics.

## Decision

### Objective

A monitor may have an availability target, `slo_target`: a percentage from 50 to 99.999 with at most three decimals, stored as `NUMERIC(6,3)` (exact, so 99.9 stays 99.9). `null` means no SLO; it is the default, so existing monitors and clients are unaffected.

The SLO counts checks, not time: availability is successful checks divided by all checks in the window. A failure is a probe result with status `failure`, the same definition as analytics and alerting.

### Window

A rolling window of the last 28 days: four whole weeks, so every weekday counts equally, and it fits in the default 30-day retention.

With a shorter retention, or for a monitor younger than 28 days, the window holds less data. The response reports the oldest check it counted (`data_from`), and the dashboard says the SLO covers only that period. The retention minimum stays 7 days: raising it would break existing configurations, and the documentation recommends at least 28 days for monitors with an SLO.

### API

- `slo_target` is added to `Monitor` and to the create and update requests. On update, omitting it keeps the current value and `null` clears it, like `alerts_enabled`.
- `GET /api/v1/monitors/{id}/slo` (viewer) returns, for the window ending now:
  - `target`, `window` (`672h0m0s`), `window_start`, `window_end`, `data_from`;
  - `total_checks`, `failed_checks`, `availability` (null without checks);
  - `error_budget`: `allowed_failures` (`total_checks × (1 − target)`), `remaining_failures` and `remaining_ratio` (1 is untouched, 0 is spent, negative is overspent);
  - `burn_rates` over the last 1 h, 6 h, 24 h and 72 h: the failure ratio in that period divided by the allowed ratio `1 − target`. A burn rate of 1 spends the budget exactly over the window; 14.4 over an hour spends 2% of it in that hour. Null for a period without checks.
- A monitor without an SLO answers `404` with `monitor has no SLO`; an unknown monitor answers `404` with `monitor not found`.

One query computes everything with `COUNT(*) FILTER (...)` over the `(monitor_id, checked_at)` index: at the 30-second minimum interval that is about 80,000 rows per monitor, a few milliseconds.

### Dashboard

- The monitor form gets an optional "SLO target (%)" field.
- The monitor detail shows, when an SLO is set: target versus 28-day availability, the remaining budget as a bar and in failed checks, and the four burn rates, highlighting those above 1.

## Consequences

- Migration `00007` adds a nullable column; no data changes.
- Burn-rate alerts (multi-window, through the existing incidents and channels), latency objectives and per-monitor windows are later steps. The response already carries the burn rates they would use.
- Counting checks means a monitor probed every 30 seconds and one probed hourly have budgets of very different sizes in checks; the ratios (`availability`, `remaining_ratio`, burn rates) compare across them.
