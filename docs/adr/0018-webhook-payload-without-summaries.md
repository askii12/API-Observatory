# ADR-0018: Webhook payload without AI summary fields

- Status: Accepted
- Date: 2026-12-20

Decided with the project owner: the three summary fields are removed from the webhook payload instead of being filled.

## Context

ADR-0012 added AI incident summaries. It decided that summaries are shown only in the API and the dashboard: "webhooks unchanged". Slack messages and emails never carry them (ADR-0014).

The webhook payload still gained the fields by accident:
- `notify.Payload` embeds `domain.Incident`, so when incidents gained `summary`, `summary_model` and `summary_created_at`, the payload gained them too.
- The notifier's query does not read those columns, so in every webhook they are `null`.
- The OpenAPI `WebhookPayload` refers to the shared `Incident` schema, where the fields are required and can hold a summary.

So the contract promises something the system never sends and was decided not to send. A receiver reading the schema may wait for a summary that cannot arrive.

## Decision

- **A payload type of its own.** The webhook's `incident` becomes a `notify` struct with exactly the fields webhooks carry:
  - `id`, `monitor_id`, `kind`, `opened_at`, `resolved_at`, `failure_count`, `last_error`;
  - the same names, types and nullability as today.
- **The summary fields are dropped.** `summary`, `summary_model` and `summary_created_at` no longer appear in the body.
- **A schema of its own.** OpenAPI gains `WebhookIncident` with those seven fields, all required, and `WebhookPayload.incident` refers to it.
- **The API is untouched.** `Incident` in the API, the dashboard and `domain.Incident` keep their summary fields.
- **Nothing else changes in delivery.**
  - Headers, the signature, retries and the test event stay as they are.
  - Signatures cover the raw body, so receivers that verify them are not affected.

A test asserts the exact set of keys in a delivered payload. A future field on `domain.Incident` then cannot leak into webhooks unnoticed.

## Consequences

- **The body shrinks by three keys.** A receiver that reads the three keys gets "absent" instead of `null`. In most JSON clients that is the same thing.
- **Strict receivers** that validate the body against the old schema, or require those keys, need the new schema. The values were always `null`, so no receiver can have depended on their content.
- **New fields need a decision.** Webhooks no longer follow `domain.Incident` automatically: a new incident field reaches webhooks only when it is added to the payload type on purpose.

## Alternatives considered

- **Keep the keys as `null` and document them.** No change for any receiver, but it keeps three fields that can never hold anything. It also leaves the shared schema wrong unless webhooks get their own schema anyway.
- **Fill them with the summary.** A summary asked for before an incident resolves would reach the `resolved` event. This reverses ADR-0012: text written by a model from endpoint error messages would go to external systems that the admin who asked for it did not choose.
