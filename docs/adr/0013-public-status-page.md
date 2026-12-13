# ADR-0013: Public status page

- Status: Accepted
- Date: 2026-12-13

Decided with the project owner: monitors are chosen by a `public` flag, the page shows 90 days of daily availability from a new daily table, only `down` incidents are public, and the page lives in the dashboard at `/status`.

## Context

The roadmap M0–M6 is done. The next step is a public status page: the services' users see whether they work and how they did lately, without an API key.

Constraints:

- Everything under `/api/v1` needs an API key (ADR-0006). A public endpoint is new attack surface: it must be read-only, cheap and bounded whatever the traffic.
- Nothing internal may leak: monitor URLs (may hold credentials), hosts, error messages (may name internal hosts and addresses), monitor IDs, locations, AI summaries (written from error texts).
- Probe results are kept 30 days by default (ADR-0005), so 90 days cannot be computed from them.
- Availability counts checks, not time: successful checks over all checks (ADR-0008). The status page uses the same definition.

## Decision

### 1. Which monitors

Monitors gain `public` (boolean, default `false`) and `public_name` (optional, at most 100 characters; the page shows it instead of `name` when set, so internal names stay internal). Both are in `Monitor` and in the create and update requests; on update, omitting them keeps the current values, like `alerts_enabled`. Only admins change monitors, so only admins publish them.

### 2. Daily availability

A new table `monitor_daily_checks(monitor_id, day, checks, failures)`, one row per monitor and UTC day, all locations together, deleted with its monitor. Migration `00012` creates it and fills it from the probe results that exist.

The worker's rule loop (ADR-0009) refreshes yesterday and today every 10 minutes from `probe_results`, an upsert over the `(monitor_id, checked_at)` index: rerunning it gives the same rows, and a day is final once tomorrow's first refresh after midnight has run. Rows older than 90 days are deleted by the retention pruner (ADR-0005), with a fixed 90 days rather than a new setting. The rows are not touched by the probe result retention, so the history outlives the raw results.

### 3. Public endpoint

`GET /api/v1/status`, without authentication, returns:

- `status`: `operational`, `partial_outage` (some public monitors down) or `major_outage` (all down), and `updated_at`;
- `monitors`, in name order: `name` (`public_name` or `name`), `status` (`operational`, `down` with an open `down` incident, or `paused` when disabled), `uptime` over the 90 days (null without checks), and `days`: 90 entries, oldest first, each with `date`, `checks`, `failures` and `availability` (null without checks). Today comes from `probe_results` directly, so it is current;
- `incidents`: `down` incidents of public monitors, open or resolved in the last 14 days, newest first: monitor name, `opened_at`, `resolved_at`.

Never returned: IDs, URLs, error messages, locations, summaries, other incident kinds (SLO burn rates and latency anomalies stay internal), monitors that are not public.

The response is computed at most every 30 seconds and cached in the API process, and sent with `Cache-Control: public, max-age=30`, so anonymous traffic costs at most one set of queries per 30 seconds and process. With no public monitor it answers `200` with empty lists and `operational`.

### 4. Dashboard

- `/status` is a page outside the sign-in: overall status, a row per monitor with 90 daily bars (coloured by availability, grey without data, the numbers on hover) and its 90-day uptime, and recent incidents. It refreshes every minute.
- The monitor form gets "Show on public status page" and "Public name"; the monitor page marks public monitors and links to `/status`.

### 5. Observability

- `observatory_worker_daily_checks_refreshes_total{result}` (`completed`, `error`).
- The pruner counts deleted rows as `observatory_retention_deleted_rows_total{table="monitor_daily_checks"}`.
- The public endpoint gets the usual request metrics and spans under its route.

## Delivery plan

One change: migration `00012`, the rollup refresh in the rule loop, pruning, the monitor fields, the public endpoint with its cache, OpenAPI, the dashboard page and form fields, docs.

## Consequences

- An unauthenticated endpoint. It reveals the public names and history of public monitors, by design, and nothing else; its cost is bounded by the cache.
- One row per monitor and day: 90,000 rows for 1,000 monitors at most.
- The migration's backfill reads all probe results once; on a large table it makes that migration take longer.
- Days before the migration that are older than the retention have no data and show grey.
- Availability of today moves during the day; closed days do not change after the next refresh.

## Alternatives considered

- **Daily availability from `down` incidents (downtime minutes).** No new table, but a monitor with alerts off would show 100%, and downtime before the incident opened (the failure threshold) would not count.
- **30 days from raw results.** No new table, but tied to the retention setting, and shorter than what status pages usually show.
- **Separate status pages with their own slug and monitor list.** Several audiences, but more model and UI than one page needs today; the `public` flag can later become membership in a default page.
- **A separate static site.** Nothing to serve from the API, but needs a build and a host, and is never current.
