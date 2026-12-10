# ADR-0006: API key authentication with admin and viewer roles

- Status: Accepted
- Date: 2026-12-10

Decided with the project owner: API keys first (user accounts later), two roles (`admin`, `viewer`), and the first key is created with a CLI command.

## Context

Every endpoint of the public API is open: anyone who can reach port 8080 can create monitors (and so make the worker send requests), read incidents, and add webhook channels. `docs/ARCHITECTURE.md` lists authentication as required before a public deployment, and the roadmap has "Authentication and RBAC" in M5.

Constraints:

- Clients today are scripts, CI jobs and the load test; the dashboard (M5) comes later.
- Monitor URLs and channel URLs may embed credentials; channel secrets are already write-only.
- The API is stateless and may run as several replicas; PostgreSQL is the only shared state (ADR-0002).

## Decision

### API keys

A key looks like `obs_` followed by 26 base32 characters (`crypto/rand.Text`, 130 bits). It is shown **once**, when created; the database stores:

| Column | Purpose |
|---|---|
| `id`, `name` | Identify the key in the API and in logs |
| `role` | `admin` or `viewer` |
| `prefix` | The first 8 characters after `obs_`, so a user can tell keys apart without the secret |
| `key_hash` | SHA-256 of the whole key, unique |
| `created_at`, `last_used_at` | Housekeeping; `last_used_at` is updated at most once a minute per key, so reads do not turn into a write per request |

SHA-256 rather than bcrypt or argon2: the key is random with 130 bits of entropy, so there is nothing to brute-force, and a fast hash keeps the per-request lookup cheap. A lookup by hash also means no timing side channel on comparing secrets.

Deleting a key revokes it at once: the next request with it is rejected. There is no expiry in this step.

### Requests

- `Authorization: Bearer <key>` on every `/api/v1/...` request.
- No or unknown key: `401` with `WWW-Authenticate: Bearer` and `{"error":"authentication required"}`.
- Valid key, role not allowed: `403` with `{"error":"insufficient role"}`.
- `/healthz`, `/readyz` and the metrics server stay open: orchestrators and Prometheus call them without credentials, and they expose no product data.
- Authentication sits inside the logging and tracing middleware, so rejected requests are still logged, traced and counted. The request log and span carry the key ID (`api_key.id`), never the key.

Each request costs one indexed lookup by `key_hash`. No cache: revoking a key must take effect at once, and the lookup is cheap compared to the queries the endpoints run.

### Roles

| Role | Allowed |
|---|---|
| `viewer` | `GET` on monitors, results, analytics and incidents |
| `admin` | Everything, including notification channels and API keys |

Notification channels are admin-only, reads included: a channel URL often embeds a token. Viewers do see monitor URLs; if those hold credentials, give the viewer no key, or keep the credentials out of the URL.

The role is checked per route when routes are registered (`requireRole(admin, handler)`), so a new route cannot be added without stating its role.

### Managing keys

- `GET /api/v1/api-keys`, `POST /api/v1/api-keys` (returns the key once), `DELETE /api/v1/api-keys/{id}`: admin only.
- An admin cannot delete the last admin key through the API: that would lock everyone out. The CLI can still create one.
- **First key:** `api create-key --name <name> --role admin` connects to the database (same `DATABASE_URL` as the server), creates the key and prints it once. In Docker: `docker compose exec api /api create-key --name ops --role admin`. Nothing secret lives in environment variables.

### No switch to turn authentication off

Authentication is always on. A switch like `AUTH_DISABLED` would sooner or later be left on in a deployment that is reachable from outside; creating a key for local development is one command.

## Consequences

- **Breaking change for existing clients:** every `/api/v1` request now needs a key. The load test gets an `-api-key` flag; the README quick start shows creating a key.
- User accounts, sessions and the dashboard login come later and can own keys without changing how requests are authenticated.
- Not in this step: key expiry, per-key rate limits, throttling failed attempts. A 130-bit key cannot be guessed, but failed attempts are visible in the HTTP metrics (`code="401"`).
