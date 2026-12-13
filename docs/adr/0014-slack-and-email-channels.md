# ADR-0014: Slack and email notification channels

- Status: Accepted
- Date: 2026-12-13

Decided with the project owner: Slack through incoming webhooks, email through one SMTP server configured in the environment, and both carry what the webhook carries, never the monitor URL.

## Context

ADR-0004 shipped webhook channels behind a transactional outbox and left other channel types for later. A team usually wants alerts where it already reads: a Slack channel or an inbox. A webhook needs a receiver someone has to build.

Constraints:

- The outbox, leases, retries and the "every enabled channel receives every incident" rule stay as they are (ADR-0004); only delivery changes per type.
- Monitor URLs may hold credentials and are never sent (ADR-0004). Monitor names and error messages are untrusted text: error messages come from monitored endpoints.
- A Slack incoming webhook URL is itself a credential, like a webhook URL with a token.
- SMTP needs a server, credentials and TLS settings: operator configuration rather than data an admin types into the dashboard.

## Decision

### 1. Channel types

`notification_channels.type` accepts `webhook`, `slack` and `email` (migration `00013`).

| Type | Fields | Secret |
|---|---|---|
| `webhook` | `url` | required, signs the body (unchanged) |
| `slack` | `url`: an incoming webhook, `https://hooks.slack.com/...` only | none |
| `email` | `recipients`: 1 to 10 addresses | none |

The constraints move from columns to rows: `url` is null for email, `secret` only for webhooks, `recipients` (a text array) only for email. `type` is optional on create and defaults to `webhook`, so existing clients keep working; it cannot change on update. Channel responses gain `recipients` (null except for email).

### 2. Content

Both carry what the webhook payload carries: event (`opened`, `resolved` or `test`), monitor name, incident kind, times, `failure_count` and `last_error`. Never the monitor URL, the monitor ID in prose, or summaries. If the worker has `DASHBOARD_URL` (optional, e.g. `https://observatory.example.com`), the message links to the monitor page.

- **Slack:** a JSON `POST` with `text` (the notification line, also used by mobile previews) and one section block in `mrkdwn`. Monitor names and errors are escaped (`&`, `<`, `>`), so they cannot form links or mentions; errors go in a code span, truncated to 500 characters.
- **Email:** plain text only (no HTML, so nothing to inject); subject `[API Observatory] Down: <monitor>` or `Resolved: ...`, with CR and LF removed from anything put in a header. One message per notification, all recipients in `To`.

### 3. Delivery

`notify` picks a sender by channel type; the outbox claim adds the type and recipients to `NotificationDelivery`.

- **Slack** goes through the webhook path: the SSRF-protected client, no redirects, 10-second timeout. Its status codes follow the existing retry rules: 2xx sent, 4xx except 408 and 429 permanent, others retried.
- **Email** uses `net/smtp` from the standard library. Environment: `SMTP_HOST`, `SMTP_PORT` (587), `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM`, `SMTP_TLS` (`starttls` by default; `tls` for implicit TLS on 465; `none` only for a local test server). Without `SMTP_HOST`, an email delivery fails permanently with `SMTP is not configured`. Replies with a 5xx code are permanent, everything else is retried. The SMTP server is operator configuration, so no SSRF check applies; a 10-second deadline covers the whole conversation.

The API process sends test events (`POST /notification-channels/{id}/test`), so it reads the same `SMTP_*` settings; `DASHBOARD_URL` is read by both too.

### 4. Dashboard and observability

- The channel form gets a type choice on create, with the URL, secret or recipients fields that type needs; the list shows the type and, for email, the recipients.
- `observatory_notifier_deliveries_total` and the delivery duration keep their labels; the delivery span gains `channel.type`. Spans and logs never carry URLs or addresses.

## Delivery plan

One change: migration `00013`, domain validation, the Slack and email senders, config, the channel API and OpenAPI, the dashboard form, docs.

## Consequences

- Email adds operator configuration to both processes, and a dependency on an SMTP relay. Delivery is at least once, as for webhooks: a retry after a lost reply can send a message twice.
- Recipients are personal data stored in the database and returned to admins.
- Slack webhooks cannot edit the message they posted, so `resolved` is a second message.

## Alternatives considered

- **Slack bot token with `chat.postMessage`.** Could update the opened message on resolve and pick channels per incident, but needs a Slack app, OAuth scopes and token storage.
- **SMTP settings per channel.** Several senders, but credentials typed into the dashboard and stored in the database, and an SSRF surface for arbitrary hosts and ports.
- **HTML email.** Richer, but needs escaping of every untrusted field and a plain-text alternative anyway.
- **Sending the monitor URL.** More context, but may leak credentials into chat history and mailboxes.
