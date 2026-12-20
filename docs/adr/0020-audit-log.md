# ADR-0020: Audit log

- Status: Accepted
- Date: 2026-12-20

Decided with the project owner:
- A record holds the action and the names of the fields that changed, never their values.
- Records are kept 365 days by default, configurable.
- Keys made with `api create-key` are recorded too.

## Context

Configuration changes through the API, made with `admin` keys (ADR-0006):
- monitors;
- notification channels;
- maintenance windows;
- API keys.

Today the only trace of who changed what is the request log. It has the key ID, method and path, but nothing about what changed. It lives wherever logs are shipped, often for days, not months.

Questions an operator asks:
- Who paused this monitor, and when?
- Which key changed the webhook URL before notifications stopped?
- Who created the admin key that is still around?

The API already knows the key of every request (`api_key_id` in logs and spans) and its request ID.

## Decision

### 1. What is recorded

One event per successful change. "Successful" means the handler got a `2xx` from the repository.

| Action | When |
| --- | --- |
| `monitor.create`, `monitor.update`, `monitor.delete` | `POST`, `PUT`, `DELETE /api/v1/monitors…` |
| `notification_channel.create`, `.update`, `.delete` | the same for `/api/v1/notification-channels…` |
| `maintenance_window.create`, `.update`, `.delete` | the same for `/api/v1/maintenance-windows…` |
| `api_key.create`, `api_key.delete` | `POST`, `DELETE /api/v1/api-keys…`, and `api create-key` |

What is not recorded:
- **Reads.**
- **Refused requests** (`400`, `401`, `403`, `404`, `409`, `429`).
- **Channel tests and AI summary requests.** They change no configuration.
- **What the worker does on its own**, like opening incidents or pruning.

Pausing a monitor is a `monitor.update` with the field `enabled`.

### 2. A record

Table `audit_events`:

| Column | Content |
| --- | --- |
| `id` | UUID |
| `occurred_at` | When the change was made, from the API's clock |
| `actor` | `api_key` or `cli` |
| `actor_key_id`, `actor_key_name` | The key that made the change and its name at that time; null for `cli`. No foreign key, so the record outlives the key. |
| `action` | From the table above |
| `target_type`, `target_id` | `monitor`, `notification_channel`, `maintenance_window` or `api_key`, and its ID. No foreign key, so a delete keeps its record. |
| `target_name` | The target's name or title at that time, so a deleted monitor is still recognizable |
| `fields` | For updates, the names of the fields whose value changed, sorted, like `{enabled}` or `{url,secret}`. Empty for create and delete. |
| `request_id` | The request's `X-Request-ID`, to find its log lines; null for `cli` |

**No values are stored, old or new.** Monitor URLs and channel URLs can hold tokens, a channel secret is a secret, and `body_contains` is what an admin decided to look for. Names are kept because they are what people recognize. They are already visible to every viewer.

**Changed fields** are those whose value differs between the stored object before and after the update. The comparison uses the API representation, so the names match the API's field names. Server-set fields (`updated_at`, `next_run_at`, `created_at`) are left out. For a channel, `secret` is listed when a new one was given: the API never returns it, so it cannot be compared.

An update that changes nothing still records an event with no fields. Someone did send it.

### 3. How it is written

The handler records the event after the repository call succeeds, using the actor from the request context. The event is not part of the change's transaction:
- Repositories stay as they are.
- A failure to write the audit record does not undo a change already made.

Such a failure:
- is logged at error level with the action and target;
- increments `observatory_api_audit_write_failures_total`;
- does not change the response.

The gap is visible and alertable, not silent. Section "Alternatives" explains why not a transaction.

`api create-key` writes its event in the same process, with `actor = cli`.

### 4. Reading it

`GET /api/v1/audit-events` (admin only):
- newest first;
- filters `target_type`, `target_id`, `actor_key_id`, `action`, `since` and `until`;
- pagination with `limit` (default 50, at most 200) and `offset`, like incidents.

The response lists events with every column above.

There is no endpoint to change or delete events. The only deletion is retention.

### 5. Retention

`RETENTION_AUDIT_LOG` on the worker, a Go duration, `8760h` (365 days) by default. The pruner (ADR-0005) deletes older events hourly in batches, with `table="audit_events"` in `observatory_retention_deleted_rows_total`.

### 6. Dashboard

An "Audit" page for admin keys, hidden for viewers:
- a table with time, key, action, target and changed fields;
- a filter by target type;
- links to targets that still exist.

The monitor page has no audit section. The page's filter by target covers that.

## Delivery plan

One change:
- migration `00017`;
- `domain.AuditEvent` and its repository;
- the field diff;
- recording in the four handlers and in `create-key`;
- the endpoint and OpenAPI;
- the retention setting and pruner;
- the metric;
- the dashboard page;
- docs.

## Consequences

- **Answers "who changed what, when" for a year** without the values. "What did it change to" is answered by the current state, or by asking the person.
- **A small, rare gap is possible:** a change that succeeded but whose event failed to write. It is counted and logged, so an alert can catch it.
- **A delete keeps a readable record**, through the name snapshot.
- **Storage stays small.** A few hundred bytes per change, and changes are rare next to checks.

## Alternatives considered

- **Old and new values with secrets masked.** More useful, but URLs and `body_contains` would need masking rules that are easy to get wrong. A missed token would sit in the table for a year.
- **Writing in the same transaction as the change.** No gap, but every repository method would need a transaction from outside or an audit argument. That is a large change across four repositories for a failure that is rare and already counted.
- **Recording from middleware by method and path.** No handler changes, but it knows neither the changed fields nor the target's name, and it would record requests that failed inside the handler.
- **Recording refused attempts.** Useful for spotting a misused viewer key, but the request log already has them with the key ID, and they would dominate the table.
