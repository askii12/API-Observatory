# ADR-0011: Multi-location checks

- Status: Accepted
- Date: 2026-12-11

Decided with the project owner: every monitor is checked from every active location, a `down` incident needs a majority of locations, and the dashboard shows each location's latest state while analytics and the SLO stay aggregated.

## Context

M6 lists multi-location checks. Today any worker may check any monitor, and the result does not say where it came from. A network problem between one data centre and the endpoint looks exactly like the endpoint being down, and pages someone.

Constraints from the existing system:

- Scheduling lives on the `monitors` row: `next_run_at`, `lease_owner`, `lease_expires_at` (migration `00003`). Workers claim due rows with `FOR UPDATE SKIP LOCKED`.
- The `down` rule (ADR-0004) keeps `consecutive_failures` and `consecutive_successes` on the monitor and opens or resolves in the same transaction as the probe result.
- Analytics, the SLO (ADR-0008), burn rates (ADR-0009) and latency baselines (ADR-0010) read `probe_results` without caring who wrote them.
- Most deployments run one worker location; nothing must change for them.

## Decision

### 1. Workers declare a location

A new setting `WORKER_LOCATION` (default `default`): a short lower-case name such as `eu-west`. Workers of one location share its schedule; several workers per location still split the work through leases, as today.

Each worker upserts a heartbeat into a table `worker_locations` (`location`, `last_seen_at`) on every poll. A location is **active** while one of its workers was seen in the last 2 minutes.

### 2. One schedule per monitor and location

Scheduling moves from `monitors` to a table `monitor_locations`:

| column | meaning |
| --- | --- |
| `monitor_id`, `location` | primary key; deleted with the monitor |
| `next_run_at`, `lease_owner`, `lease_expires_at` | as on `monitors` today |
| `consecutive_failures`, `consecutive_successes` | the `down` rule's counters, per location |
| `down` | this location has reached the failure threshold and not yet the recovery threshold |

Workers claim and complete rows of **their own location**. On its heartbeat a worker inserts missing rows for its location (`INSERT … SELECT … ON CONFLICT DO NOTHING`), so a new location or a new monitor is picked up within one poll, due at once. The migration moves the existing schedule and counters into rows of location `default`.

In the API, a monitor's `next_run_at` is the earliest of its active locations; changing the interval or resuming a monitor sets all its rows, as it sets the one column today. The columns on `monitors` are dropped.

Rows of a location inactive for 24 hours are deleted by the retention job (ADR-0005).

### 3. Probe results record the location

`probe_results.location TEXT NOT NULL DEFAULT 'default'`, returned as `location` in the results API. Analytics, the SLO, burn rates and latency baselines keep reading all locations together.

### 4. Down needs a majority of active locations

Each result updates its own location's counters and `down` flag, with the thresholds of ADR-0004. In the same transaction, which locks the monitor row as today:

- a `down` incident **opens** when more than half of the active locations are down;
- it **resolves** when half or fewer are.

With one location this is the current rule exactly. With three, one failing location never pages; two do. An inactive location's flag is ignored, so a location going away cannot hold an incident open.

The incident's `last_error` names the failing locations and the latest error, for example `down in eu-west, us-east (2 of 3): connection refused`. `failure_count` stays the opening location's consecutive failures.

### 5. API, dashboard, observability

- `location` on probe results; a new endpoint `GET /api/v1/monitors/{id}/locations` (viewer) with, per active location: last check time, status, latency and the `down` flag.
- Monitor detail shows a location table above the charts when there are two or more locations.
- Logs and traces of a check carry `location`; workers expose `observatory_worker_info{location}`.

## Delivery plan

One change: migration `00010`, worker heartbeat and per-location scheduling, the majority rule, the endpoint, the dashboard table, docs.

## Consequences

- One-location deployments behave as before; the migration only moves data.
- Each extra location multiplies checks and probe result rows by its count; retention and the hourly baseline grow with it.
- A latency baseline mixes locations. If a location joins or leaves, the median moves and may open or close a latency anomaly once; per-location baselines are a later step.
- The SLO counts every location's checks: one location's network trouble spends error budget even when it never opens an incident. This is deliberate: users in that region saw the failure.
- Two minutes of missed heartbeats remove a location from the majority; a partitioned location cannot page alone.

## Alternatives considered

- **Locations listed on each monitor.** More control, but a field to validate, edit and keep in sync with deployed workers; deferred until someone needs to exclude a location.
- **Any single location opens the incident.** Shows regional problems sooner, but brings back the false pages this is meant to remove.
- **Keep scheduling on `monitors` and let each location claim by a per-location column.** Needs a column per location; does not scale to an unknown set.
