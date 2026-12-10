# ADR-0005: Data retention for probe results and notifications

- Status: Accepted
- Date: 2026-12-10

The project owner delegated this decision to the implementing engineer.

## Context

Two tables grow without bound:

- `probe_results`: one row per probe. 1,000 monitors at the default 60 s interval write about 1.4 million rows a day, 43 million a month.
- `notifications`: one row per incident change and channel. Small, but sent and failed rows are never needed again after a while.

ADR-0002 and ADR-0003 deferred retention, and ADR-0004 listed the outbox as needing a policy. Constraints:

- The analytics endpoint covers at most 7 days (`maxAnalyticsRange`), so results younger than that must stay.
- Result history is paginated (FR-08) and has no promised depth.
- Incidents are few (one per outage) and are the history users care about; notifications reference them.
- Several workers may run at once.

## Decision

### What is kept

| Table | Rule | Default | Setting |
|---|---|---|---|
| `probe_results` | delete rows whose `checked_at` is older than the retention | 30 days | `RETENTION_PROBE_RESULTS` |
| `notifications` | delete `sent` and `failed` rows created before the retention; never `pending` ones | 30 days | `RETENTION_NOTIFICATIONS` |
| `incidents` | kept | forever | — |

Settings are Go durations (`720h` is 30 days). `0` keeps everything. A probe result retention must be at least 7 days, the analytics window; a shorter one is rejected at startup instead of silently breaking analytics.

### How it is deleted

A **pruner loop in the worker process**, like the notifier:

- Runs at startup and then every hour.
- Deletes in batches of 10,000 rows (`DELETE ... WHERE id IN (SELECT id ... ORDER BY <time> LIMIT n)`), using the existing time indexes, until a batch comes back short. Each batch is its own short transaction, so locks are brief and autovacuum can keep up; a backlog after enabling retention on a large table drains over several batches instead of one huge transaction.
- Only one worker prunes at a time: the loop takes a PostgreSQL session advisory lock (`pg_try_advisory_lock`) and skips the round if another worker holds it. Without the lock, workers would compete for the same rows for nothing.
- Deleting does not shrink the table files: autovacuum makes the space reusable for new rows, so the table stays around its steady-state size.

### Rejected: monthly partitions

Partitioning `probe_results` by `checked_at` and dropping whole partitions is cheaper per deleted row and avoids vacuum work. It needs the existing table rebuilt, partitions created ahead of time and indexes per partition; batched deletes are enough at the scale of a first deployment. It is the next step if deletes ever cannot keep up, and the retention settings carry over unchanged.

## Consequences

- Storage is bounded by retention × write rate: about 43 million result rows for 1,000 monitors at 60 s with the defaults.
- Results older than the retention are gone: the history endpoint returns fewer pages, and nothing can compute availability over a period longer than the retention.
- The `notifications` history (delivery attempts and errors) is kept for troubleshooting only for the retention period.
- Pruning appears in the worker's metrics and logs, so a stalled pruner is visible.
