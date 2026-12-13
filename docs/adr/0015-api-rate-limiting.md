# ADR-0015: API rate limiting

- Status: Accepted
- Date: 2026-12-13

Decided with the project owner: counters in the memory of each API process; limits per API key for authenticated requests and per client IP for open requests and failed authentication; the client IP comes from `X-Forwarded-For` only when the connection is from a trusted proxy.

## Context

`docs/ARCHITECTURE.md` (section 7) asks for rate limits before a public deployment. Today nothing bounds how fast a client may call the API:

- The public status page (ADR-0013) is open to anyone. Its 30-second cache bounds database load, but not request handling.
- Every request with a bearer token that looks like a key costs a database lookup (ADR-0006), so guessing keys is limited only by the server's speed.
- One runaway script with a valid key, such as a dashboard tab left polling or a broken integration, can take the database pool from everyone else.

Constraints:

- One API process today, possibly a few behind a load balancer later. Adding a shared store, such as Redis, would add a dependency (ADR-0002 keeps PostgreSQL as the only one).
- The dashboard's nginx (ADR-0007) proxies `/api/` and sets `X-Forwarded-For`. Without trusting it, every dashboard user shares the proxy's address; trusting the header from anyone lets clients choose their own address.
- Health checks and the metrics server are called by orchestrators and Prometheus and must not be limited.

## Decision

### 1. What is limited

| Scope | Applies to | Counted by | Default |
|---|---|---|---|
| `key` | Every authenticated `/api/v1` request, after the key is checked | API key ID | 20 requests/s, burst 100 |
| `ip` | Open `/api/v1` routes: `GET /api/v1/status` | client IP | 5 requests/s, burst 30 |
| `auth` | Failed authentication (401) | client IP | 10 per minute, burst 10 |

- The `auth` bucket is checked before the key lookup and charged only when authentication fails. A client past it gets 429 without a database query, even with a valid key, until the bucket refills; clients that authenticate never touch it.
- A 403 (valid key, lesser role) is charged to the key's bucket, not to `auth`.
- `/healthz`, `/readyz` and the metrics server are not limited.
- IPv6 clients are counted by their /64 network, since one host usually has a whole /64; IPv4 by the address.

### 2. Algorithm and storage

A token bucket per scope and client, in the memory of the API process (standard library only, no `x/time/rate`). Each bucket holds up to `burst` tokens and refills at the rate; a request takes one token.

- Buckets idle long enough to be full again are dropped by a sweep every minute, so memory follows the active clients.
- Each scope holds at most 100,000 buckets. When that is reached, new clients of that scope are limited until the sweep frees room: attackers with many addresses can then crowd out new clients of the same scope, but not exhaust memory or affect clients already tracked.
- With several API processes, each enforces the limits on its own, so the effective limit is N times higher behind a load balancer that spreads requests. This is accepted: the goal is protection from runaway clients, not exact quotas.

### 3. Client IP

`TRUSTED_PROXIES` lists addresses or CIDR ranges (comma-separated, empty by default). If the connection comes from a trusted address, `X-Forwarded-For` is read from right to left, skipping trusted addresses; the first one that is not trusted is the client. Otherwise, or if the header is missing or malformed, the connection's address is used. `X-Real-IP` and `Forwarded` are not read.

Docker Compose pins the dashboard container to a fixed address on its network and trusts only that address. Trusting the whole network would also trust connections to the published API port from the host, which arrive through the network's gateway.

### 4. Response

A limited request gets `429 Too Many Requests` with `Retry-After` (whole seconds until a token is available, at least 1) and the usual JSON error, `{"error":"rate limit exceeded"}`. No `RateLimit-*` headers: the IETF draft is not final.

The OpenAPI contract documents 429 on every limited operation. The dashboard shows the error like any other API error.

### 5. Configuration and observability

- `RATE_LIMIT_ENABLED` (`true`). Then for each scope `RATE_LIMIT_KEY_RPS` / `RATE_LIMIT_KEY_BURST`, `RATE_LIMIT_IP_RPS` / `RATE_LIMIT_IP_BURST`, and `RATE_LIMIT_AUTH_PER_MINUTE` / `RATE_LIMIT_AUTH_BURST`, with the defaults above. Rates may be fractional; bursts are at least 1.
- `TRUSTED_PROXIES`, as above.
- Metric `observatory_http_rate_limited_total{scope}`. Request logs already record the 429 and the key ID; the request span gets `rate_limit.scope`. IP addresses are not put in metrics labels.

## Delivery plan

One change: the limiter and client-IP code in `internal/transport/http`, wired around the router and in `Authenticator.Require`; config; Compose; OpenAPI; docs.

## Consequences

- Clients get a defined answer when they go too fast, and key guessing costs no database queries past ten tries a minute per address (or /64).
- Limits are per process and reset on restart.
- A misconfigured `TRUSTED_PROXIES` either puts all dashboard users in one `ip` and `auth` bucket (too narrow) or lets clients pick their address (too wide). Both are operator configuration and documented.
- Clients behind one NAT share the `ip` and `auth` buckets; with valid keys they are counted per key.

## Alternatives considered

- **Counters in PostgreSQL.** One limit across all API processes, but a write per request on the database the limiter is meant to protect.
- **Only per IP.** Simpler, but all clients behind one NAT or proxy share one limit, and one key cannot be throttled on its own.
- **Limiting at nginx (`limit_req`).** Covers only traffic through the dashboard container; direct API clients would bypass it.
- **`golang.org/x/time/rate`.** A well-tested limiter, but the bucket is a few dozen lines and the project prefers the standard library.
