# ADR-0016: Maintenance windows

- Status: Accepted
- Date: 2026-12-14

Decided with the project owner:
- During a window no new incidents open.
- Checks in a window count neither for nor against availability or the SLO.
- Windows are one-off, with a start and an end.
- The public status page shows the windows of public monitors.

## Context

Planned work takes services down on purpose. Today such work has several unwanted effects:
- It opens `down` incidents and sends notifications.
- It burns the SLO error budget and can open burn-rate incidents (ADR-0009).
- It can open latency anomalies (ADR-0010) and pull down the public 90-day uptime (ADR-0013).

The only way around this is to pause the monitor, which also stops the checks. Nobody then sees whether the service came back, and the gap looks like missing data.

Constraints:

- **Checks keep running and are stored.** The window changes how they are judged, not whether they happen.
- **Incident decisions are transactional.** They are made in transactions that lock the monitor row:
  - `ProbeResultRepository.Record` for `down` incidents (ADR-0004, ADR-0011);
  - `RuleStore.Apply` for burn rates and latency anomalies.

  The window check must happen in the same place.
- **Many queries count checks.** The SLO, burn rates, latency baselines and anomalies, analytics, and the daily rollup of the status page all count checks from `probe_results`.
- **Contracts stay compatible.** Only additive changes to the API and the status page.

## Decision

### 1. Model

Two new tables:

- **`maintenance_windows(id, title, starts_at, ends_at, created_at, updated_at)`**
  - `title`: 1–100 characters.
  - `starts_at < ends_at`, and a window is at most 7 days long. The database enforces both.
- **`maintenance_window_monitors(window_id, monitor_id)`**
  - Each window covers 1–1000 monitors.
  - Rows are deleted with the window or with the monitor.

A monitor is **in maintenance** at time `t` when one of its windows has `starts_at <= t < ends_at`. Windows may overlap.

### 2. Checks are marked when recorded

`probe_results` gains `maintenance boolean NOT NULL DEFAULT false`:
- `Record` sets it in its transaction when the monitor is in maintenance at the result's `checked_at`.
- On PostgreSQL 11+ adding the column with a constant default does not rewrite the table.

The mark is written once and not recomputed:
- Creating, changing or deleting a window does not change checks already recorded.
- A window created after the fact does not rewrite history.

This is what keeps every counting query a simple `AND NOT maintenance` over the existing indexes, instead of a join against windows in each of them. The API reports the flag on probe results.

### 3. Incidents

- **`down` incidents.** In maintenance, `Record` still updates the per-location counters and `down` flags, but it never opens an incident.
  - After the window, the first result that still finds a majority of locations down opens the incident at once.
  - Its `failure_count` includes the failures made during the window.
- **Burn-rate and latency-anomaly incidents.** `RuleStore.Apply` does not open them while the monitor is in maintenance at evaluation time.
- **Incidents already open** when a window starts resolve as usual, with their notifications. A window hides new trouble; it does not hide recovery.
- **Counting.** Every opening skipped is counted, so suppression is visible: `observatory_incidents_suppressed_total{kind}`.

### 4. Availability and SLO

Checks marked `maintenance` are left out, from both the total and the failures, of:
- the SLO window and burn rates (ADR-0008, ADR-0009);
- the latency baseline and anomaly windows (ADR-0010);
- the availability series of the analytics API;
- the status page's daily rollup `monitor_daily_checks` and today's numbers (ADR-0013).

A day spent entirely in maintenance has no checks and shows grey, like a day without data. Latency charts, the result list and the AI-summary input still show every check.

### 5. API

`/api/v1/maintenance-windows`:

| Method | Path | Role | |
|---|---|---|---|
| GET | `/maintenance-windows` | viewer | Filter `state=active\|upcoming\|past` and `monitor_id`; newest `starts_at` first; `limit`/`offset` as elsewhere |
| POST | `/maintenance-windows` | admin | `title`, `starts_at`, `ends_at`, `monitor_ids` |
| GET | `/maintenance-windows/{id}` | viewer | |
| PUT | `/maintenance-windows/{id}` | admin | Same body |
| DELETE | `/maintenance-windows/{id}` | admin | |

Validation:
- An unknown monitor ID is `400`.
- `ends_at` must not be in the past on create or update. Changing a window that has already ended is `409`.
- `starts_at` may be in the past, so maintenance can be declared "from now". To end a window early, set `ends_at` to now or delete the window.

Responses carry `state` (`upcoming`, `active`, `ended`), computed at read time.

### 6. Status page

`GET /api/v1/status` gains:
- **`maintenance`**: windows that are active or start within the next 7 days and cover at least one public monitor.
  - Each entry has `title`, `starts_at`, `ends_at` and the public names of its public monitors.
  - Nothing about non-public monitors is shown.
- **A monitor `status` value `maintenance`** while one of its windows is active. Precedence: `paused` > `maintenance` > `down` > `operational`.

The overall `status` ignores monitors in maintenance. It keeps its three values.

The title is the only free text the page publishes, and only admins write it. The dashboard form says it is public.

### 7. Dashboard

- **Maintenance page:** a list of upcoming, active and past windows. Admins create, edit and delete them, choosing monitors from a list. Times are entered in local time and sent as UTC.
- **Monitor page:** the monitor's active and upcoming windows.
- **Status page:** a banner for active and upcoming windows, and the "Maintenance" monitor status.

### 8. Retention

Windows that ended more than 90 days ago are deleted by the retention pruner, together with their monitor rows. They are counted as `observatory_retention_deleted_rows_total{table="maintenance_windows"}`. The marks on the checks outlive their windows until the checks themselves expire.

## Delivery plan

One change:
- migration `00014`;
- the domain type with validation;
- the repository;
- the marking and suppression in `Record` and `Apply`;
- the counting queries;
- handlers and OpenAPI;
- the status page fields;
- the dashboard pages;
- retention;
- docs.

## Consequences

- **The mark is fixed when the check is recorded.** A window entered late does not clean up incidents or numbers already recorded; windows must be declared before the work, or at its start.
- **`Record` gains one indexed lookup** per check, inside its existing transaction.
- **Every counting query changes,** and must keep doing so: a new query over `probe_results` that judges availability has to leave out `maintenance`.
- **A failure that outlasts the window gets an incident at once,** without a new threshold. This is the point: work that overruns is noticed.
- **Admin-written titles become public** for windows that cover public monitors.

## Alternatives considered

- **Compute maintenance at read time from the windows.** Edits would apply retroactively. But every counting query would have to join against windows by time range, including the hot burn-rate query and the rollup, and past numbers would change whenever a window was edited.
- **Open incidents but send no notifications.** History would be complete. But the SLO and burn rates would still see the outage, and incidents that nobody is told about clutter the list. The owner chose not to open them.
- **Recurring windows (weekly schedule, time zone).** They cover routine maintenance. But they bring DST rules and schedule expansion; one-off windows can be created by a script until there is a need.
- **Pausing the monitor.** Nothing new to build. But no checks run, recovery goes unseen, and the gap looks like an outage of the monitoring.
