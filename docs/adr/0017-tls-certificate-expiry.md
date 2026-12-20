# ADR-0017: TLS certificate expiry

- Status: Accepted
- Date: 2026-12-20

Decided with the project owner:
- The warning threshold is set per monitor, 14 days by default.
- Every check stores the certificate expiry it saw.
- The expiry that counts is the earliest one in the certificate chain.

## Context

An expired certificate takes a service down as surely as a crash. Today the probe notices only once it has happened: the TLS handshake fails, the check fails, and a `down` incident opens. Renewal usually needs a person or a broken automation fixed, so the warning should come days before.

What exists:

- **The probe already has the information.** It completes the TLS handshake on every `https` check, so the verified chain is in `response.TLS` at no extra cost.
- **The rule loop** (ADR-0009, ADR-0010) runs once a minute, one worker at a time. It opens and resolves rule incidents through `RuleStore.Apply`, with notifications, and respects maintenance windows (ADR-0016).
- **Incident kinds** are a closed list checked by the database and the API.

## Decision

### 1. What the probe records

`probe_results` gains `tls_expires_at` (nullable `timestamptz`). It is set when a check got a response over TLS. It is null for `http` URLs, and for checks that failed before a response, an expired or otherwise invalid certificate included; those checks fail as today.

The value is the earliest `NotAfter` in the chain a client relies on:
- For each verified chain, the probe takes the earliest `NotAfter` among its certificates, leaving out the trust anchor. Roots live in each client's trust store, so the root in the worker's store says nothing about what clients see.
- With several verified chains (cross-signed intermediates), the probe takes the latest of those values: a client can build that chain.

The API returns `tls_expires_at` on probe results.

### 2. Threshold

Monitors gain `tls_expiry_days`:
- an integer from 0 to 365, default 14;
- 0 turns the warning off.

It is in `Monitor` and in the create and update requests. On update, omitting it keeps the current value, like `alerts_enabled`.

Existing monitors get 14 days, so the first rule round after the upgrade may open warnings for certificates that already expire within 14 days.

### 3. Incident kind `tls_expiry`

The database and the API accept a fifth kind, `tls_expiry`.

**Which expiry counts.** In each location, the latest check of the last 24 hours that has `tls_expires_at`. Across locations, the earliest of those values. Different locations can reach different servers behind one name (a CDN, a load balancer), and the worst one decides.

**Which monitors the rule loop evaluates.** Every minute it looks at:
- monitors that are enabled, have alerts on, `tls_expiry_days > 0` and that value;
- monitors with an open `tls_expiry` incident.

**Opening and resolving.**
- An incident opens when `expires_at - now <= tls_expiry_days`.
- It resolves when a newer value is beyond the threshold, typically after renewal.
- It also resolves when the monitor stops qualifying: disabled, alerts off, or `tls_expiry_days` set to 0.
- Without any value in 24 hours the incident stays as it is. This happens for an `http` URL, a monitor that only fails, or a certificate that already expired; the probe failures then open the `down` incident.

**Recorded fields.**
- `failure_count` is 1, because the database requires a positive count.
- `last_error` says when the certificate expires and in how many days, for example `certificate expires 2027-01-02 (in 9 days)`.

**What follows from the existing rules.**
- Notifications go to every enabled channel, as for other kinds.
- No incident opens in a maintenance window (ADR-0016).
- Skipped openings count in `observatory_incidents_suppressed_total{kind="tls_expiry"}`.
- `observatory_worker_incidents_total` gains the kind.

**Not public.** `tls_expiry` stays off the public status page, like the other non-`down` kinds (ADR-0013).

### 4. Dashboard

- **Monitor form:** "Warn before certificate expiry (days)", 0 for off.
- **Monitor page:** the certificate's expiry from the latest check, for example "Certificate expires 2 Jan 2027 (in 13 days)". It is highlighted when within the threshold.
- **Incident lists and messages:** label the kind "TLS certificate expiry".

## Delivery plan

One change:
- migration `00015`: the two columns and the kind;
- the probe reading the chain, with tests against local TLS test servers;
- the rule;
- API fields and OpenAPI;
- notification titles;
- dashboard;
- docs.

## Consequences

- **Storage.** One nullable column per check: 8 bytes per row on `https` monitors, nothing on `http` ones.
- **Hostname mismatches and untrusted chains** are not covered here. They fail the handshake, so the check fails and `down` handles them.
- **Renewal shows within one check.** After renewal the incident resolves within a minute of the next check in each location that saw the old certificate. A location that stops getting responses keeps its old value for up to 24 hours.
- **The worker's trust store decides which chains are verified.** A chain that only some clients trust is judged by the worker.

## Alternatives considered

- **One global threshold from the environment.** Less to configure, but no exceptions. Short-lived certificates (for example 7-day ones) would warn constantly.
- **Only the latest expiry on the monitor.** Less data, but no history of renewals, and a second write per check to another table.
- **The leaf certificate only.** What most tools do, but an expiring intermediate breaks clients just the same and would go unnoticed.
- **A separate TLS check on its own schedule.** It could see expired certificates too, but it adds a second connection per monitor and a scheduler for little gain over reading the handshake the probe already does.
