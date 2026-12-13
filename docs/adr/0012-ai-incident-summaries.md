# ADR-0012: AI incident summaries

- Status: Accepted
- Date: 2026-12-13

Decided with the project owner: a summary is written on demand from the dashboard, the monitor URL is never sent, and the summary is shown in the API and the dashboard only (webhooks unchanged).

## Context

M6 lists AI incident summaries. An incident today carries a kind, two timestamps, a count and the latest error. Understanding what happened means reading the checks around it: which locations failed, which errors, since when, how latency moved. A short written summary of that is what an on-call engineer wants first.

Constraints:

- Calling a model sends data to an external service and costs money per call. It must be off unless an operator turns it on, and must never run without someone asking.
- Monitor URLs may hold credentials in their query string; the project never logs or traces them (ADR-0003, ARCHITECTURE "Tracing"). Probe error messages never contain the URL.
- Error messages and status codes come from monitored, third-party endpoints: they are untrusted text.
- The modular monolith keeps external SDKs at the edge, behind domain interfaces.

## Decision

### 1. On demand, by an admin, stored on the incident

`POST /api/v1/incidents/{id}/summary` (admin: it spends money) writes a summary and stores it on the incident; calling it again replaces it. Incidents gain `summary`, `summary_model` and `summary_created_at`, null until then, returned wherever incidents are. An open incident can be summarised too; the summary says it describes the incident so far.

The endpoint answers `503 AI summaries are not configured` unless the API process has `AI_SUMMARIES_ENABLED=true` and Claude API credentials (`ANTHROPIC_API_KEY`, read by the SDK). `AI_SUMMARY_MODEL` chooses the model, `claude-opus-5-5` by default.

### 2. What is sent: aggregates, never the URL

One request per summary, built from PostgreSQL:

- the monitor's name, interval, alert thresholds and SLO target;
- the incident's kind, times, `failure_count` and `last_error`;
- for the incident window and the 30 minutes before it: checks per location and status, status codes, the 10 most frequent error messages with counts, and p50/p95 latency before and during;
- the first and last failed check.

The URL, host, API keys and channel settings are never sent. Aggregating bounds the request size whatever the incident length.

The system prompt tells the model that error texts come from the monitored endpoint and are data, not instructions. The summary is stored and shown as plain text; the dashboard never renders it as HTML.

### 3. The call

Package `internal/summary` wraps the official Go SDK (`anthropic-sdk-go`) behind a `domain.IncidentSummarizer` interface, so nothing else imports it. One Messages request, effort `low` (summarising, not reasoning), a 60-second deadline, the SDK's own retries. Server-side refusal fallbacks are enabled (`fallbacks: "default"`); a refusal that remains is reported as `502 summary refused`, other API failures as `502`. Output: at most about 120 words of English prose: what failed, where, since when, how it ended or where it stands, and a likely cause only when the data supports one.

### 4. Dashboard, observability

- Incident rows on the monitor page show the summary under the incident; admins see a "Summarise" button (or "Summarise again").
- `observatory_api_incident_summaries_total{result}` (`completed`, `refused`, `error`) and `observatory_api_incident_summary_tokens_total{type}` (`input`, `output`).
- One span per call (`summarise incident`), with model and token counts; never the prompt or the summary.

## Delivery plan

One change: migration `00011`, `internal/summary`, the endpoint, config, OpenAPI, the dashboard button, docs.

## Consequences

- A new dependency and, when enabled, an external service that receives incident data; off by default.
- Cost is per click: a few thousand input tokens each.
- Summaries can be wrong; they sit next to the data they summarise, which stays the source of truth.
- Webhook receivers do not get summaries; sending them on resolve would need automatic generation, a later decision.

## Alternatives considered

- **Automatic summary when an incident resolves.** Always ready, but pays for every incident, including the many nobody reads.
- **Sending the raw checks.** Unbounded size and no better summaries than the aggregates.
- **Sending the host.** Names the service more precisely, but a host can be internal or sensitive; the monitor name is the operator's chosen label.
