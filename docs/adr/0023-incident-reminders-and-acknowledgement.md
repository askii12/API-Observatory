# ADR-0023: Incident reminders and acknowledgement

- Status: Accepted
- Date: 2026-12-20

Decided with the project owner:
- The reminder interval is a monitor field; 0 turns reminders off.
- Only `down` incidents send reminders.
- Acknowledging an incident stops its reminders. It sends no notification of its own and cannot be undone.
- Only `admin` keys acknowledge.

## Context

A `down` incident sends one `opened` notification to every enabled channel and one `resolved` when it ends (ADR-0004). If the `opened` message is missed (a busy channel, a night, a holiday), nothing reminds anyone that the service is still down. Hours later the only trace is the open incident in the dashboard.

Paging tools solve this by repeating the alert until someone takes it. That needs two things this project lacks: a repeated notification, and a way to say "someone is on it" so the repetition stops.

The outbox allows each event once per incident and channel: `UNIQUE (incident_id, channel_id, event)`, events `opened` and `resolved`.

## Decision

### 1. Interval on the monitor

A monitor has `reminder_minutes`: 0 (the default, no reminders) or 15 to 1440. It sits next to the alert thresholds, so a payment API can remind every 15 minutes and an internal tool every few hours. Existing monitors get 0, so nothing changes until an admin turns it on.

15 minutes is the floor: shorter intervals turn a channel into noise. 1440 is a day.

### 2. Which incidents remind

A `down` incident reminds while all of these hold:
- it is open and not acknowledged;
- its monitor has `alerts_enabled` and `reminder_minutes > 0`;
- the monitor is not in an active maintenance window (ADR-0016).

The first reminder is due `reminder_minutes` after `opened_at`, each next one `reminder_minutes` after the previous. A reminder that comes due during maintenance or while alerts are off is skipped, not queued for later. Burn-rate, anomaly and TLS expiry incidents never remind: they are slow and already repeat by nature.

There is no limit on the number of reminders. Acknowledging is how they stop; a cap would stop them for an outage nobody has seen.

### 3. Sending

A worker job runs every minute. In one transaction it:
- selects the due incidents with `FOR UPDATE SKIP LOCKED`, so workers in several locations never send one reminder twice;
- writes an outbox row per enabled channel with event `reminder`;
- sets the incident's `reminded_at` and increments `reminder_count`.

Delivery, retries and failure handling are the outbox's (ADR-0004). The unique key gains `sequence`, the reminder's number (0 for `opened` and `resolved`), so each reminder reaches each channel once.

- **Messages** read "Still down: *name*, for 1 h 15 min", with the latest error, like `opened`.
- **The webhook payload** has `"event": "reminder"` and `reminder_count`. A receiver that only knows `opened` and `resolved` sees a new event value, but only from monitors where an admin turned reminders on.

### 4. Acknowledging

`POST /api/v1/incidents/{id}/acknowledge`, admin only:
- sets `acknowledged_at` and the acknowledging key (`acknowledged_by`: key ID and name);
- returns the incident;
- is idempotent: a second call returns the incident unchanged;
- refuses a resolved incident with `409`, since nothing is left to stop.

Any open incident can be acknowledged, not only `down`, so the dashboard shows who is on any problem. There is no un-acknowledge: a mistaken acknowledgement only stops reminders, and the incident still resolves and notifies as usual.

Acknowledging sends nothing to channels. It is recorded in the audit log (ADR-0020) as `incident.acknowledge`, a new target type and verb. Incidents in API responses gain `acknowledged_at`, `acknowledged_by`, `reminded_at` and `reminder_count`.

### 5. Dashboard

- The monitor form sets the reminder interval (off, or minutes).
- Open incidents, on the incidents page and the monitor page, show "Acknowledge" to admins, and who acknowledged and when to everyone.

## Delivery plan

One change:
- migration `00020`: monitor column; incident columns; outbox `sequence`, the new unique key and the `reminder` event; the audit target type;
- domain rules for when a reminder is due;
- the reminder job in the worker, with a metric of reminders queued;
- notification messages and the webhook payload;
- the acknowledge endpoint and audit event;
- OpenAPI;
- dashboard: form field, acknowledge button, acknowledgement display;
- docs.

## Consequences

- **A missed alert is repeated** until someone acknowledges the incident or it resolves.
- **The team can see who took an incident** in the dashboard and the audit log; channels do not hear about it.
- **More outbox rows** for long outages: one per channel per interval. Retention of notifications follows incidents (ADR-0005).
- **A new webhook event** appears only for monitors with reminders turned on.

## Alternatives considered

- **Interval per channel.** Lets Slack repeat while a webhook stays quiet, but every monitor would repeat equally, and the urgency belongs to the service.
- **One worker-wide setting.** Simplest, but no difference between critical and minor services.
- **Reminders for every incident kind.** Burn-rate and TLS incidents last for hours or days by design; repeating them is noise.
- **An `acknowledged` notification.** Tells the channel someone took it, at the cost of one more event for every receiver; the dashboard and audit log show it already.
- **Acknowledging with a viewer key.** On-call people often look with one, but viewers change nothing today; widening that is its own decision.
- **A reminder cap.** Limits noise from a forgotten incident, but stops paging for exactly the outage nobody has seen.
