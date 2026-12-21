# Web dashboard

React + TypeScript dashboard for API Observatory (ADR-0007): monitor list with current state, monitor detail with availability and latency charts, the availability SLO and error budget when the monitor has a target with its open burn-rate alerts, an open latency anomaly above the latency chart, each location's state when there are several, incidents with their AI summaries (ADR-0012) and recent checks, and open incidents. With an `admin` key it also creates, edits, pauses and deletes monitors, and manages notification channels: create, edit, send a test event, delete; and asks for an incident's AI summary ("Summarise", a billed Claude API call; summaries are shown as plain text). `/maintenance` lists active, upcoming and past maintenance windows (ADR-0016); admins plan them (title, start and end in local time, monitors), edit those not yet ended and delete them. The monitor page shows its active and upcoming windows and marks checks made in one, and when the latest check's TLS certificate expires, highlighted within the monitor's warning threshold (ADR-0017), which the monitor form sets. The form also sets the expected status codes and text the response must contain (ADR-0019), which the monitor page shows. It also sets the method and request headers (ADR-0021): stored header values are never shown, and a stored header left empty keeps its value; the monitor page shows the method and header names. Monitors have tags and a status page group (ADR-0022): the form edits both, the list shows tags and filters by them, all of them having to match; the filter is kept in the URL (`/?tag=env:prod`) so a filtered list can be shared, and the monitor page links each tag to it. The status page draws a heading per group when there is more than one. The monitor form sets how often an open `down` incident's notification repeats (ADR-0023); open incidents, on the incidents page and the monitor page, have an "Acknowledge" button for admins, and show who acknowledged them. A channel can be routed by tags (ADR-0024): the form suggests monitor tags in use and warns about a tag no monitor has, and the channel list shows each channel's tags, linked to the monitors with them, or "All". `/status` is the public status page (ADR-0013), shown without a key: overall state, 90 daily availability bars per public monitor and recent `down` incidents; active and upcoming maintenance; the monitor form marks a monitor public and sets its public name.

It is a client of the public API only and signs in with an API key, kept in `sessionStorage` until the tab closes; any `401` (for example a revoked key) returns to the sign-in screen. Use a `viewer` key to look and an `admin` key to make changes. The dashboard finds the role by calling the admin-only `GET /api/v1/api-keys` (200 or 403) and shows the change actions only to admins; the API enforces roles either way.

## Development

Node.js does not need to be installed: the commands run in `node:22-alpine`, with `node_modules` in a Docker volume so it stays off the Windows file system. From the repository root, in PowerShell:

```powershell
# Install dependencies (once, and after package.json changes)
docker run --rm -v "${PWD}/web:/app" -v observatory-web-modules:/app/node_modules -w /app node:22-alpine npm ci

# Dev server on http://localhost:5173
docker run --rm -p 5173:5173 -v "${PWD}/web:/app" -v observatory-web-modules:/app/node_modules -w /app node:22-alpine npm run dev

# Type check, tests (Vitest, jsdom), production build to web/dist
docker run --rm -v "${PWD}/web:/app" -v observatory-web-modules:/app/node_modules -w /app node:22-alpine sh -c "npm run typecheck && npm test && npm run build"
```

The dev server proxies `/api` and `/healthz` to the API on the host (`http://host.docker.internal:8080`; override with `-e API_PROXY_TARGET=...`), so run the API first (`go run ./cmd/api`) and create a key with `go run ./cmd/api create-key -name dashboard -role viewer`.

## Layout

| Path | Contents |
|---|---|
| `src/api/` | Typed API client; the key is sent only in the `Authorization` header |
| `src/auth.tsx` | Sign-in state, the key in `sessionStorage` and the key's role |
| `src/useApi.ts` | Loads data, refreshes it every 30 s, signs out on `401` |
| `src/pages/` | Monitor list, monitor detail, monitor form (create and edit), open incidents, notification channels and their form, maintenance windows and their form, the public status page |
| `src/components/charts.tsx` | Availability and latency charts as plain SVG |

Forms check fields with the API's own limits, no stricter, and count names and secrets in UTF-8 bytes as the API does (Go's `len`): the API answers any invalid field with one generic message, so the form names the field itself. Edits always send every field, so a `PUT` never relies on server defaults; pausing sends the monitor unchanged except `enabled`.

Channel secrets are write-only: the form can generate one (32 random bytes, hex) to copy to the receiver, and leaving it empty on edit keeps the current secret. The Channels page is shown to admins only; channel reads are admin-only in the API too, since webhook URLs often hold tokens. So is `/audit`, the audit log (ADR-0020): who changed what and when, with the names of changed fields, filtered by target type, 50 events a page; targets that still exist are linked. And `/keys`, the API keys (ADR-0006): name, role, prefix, created and last used; an admin creates a key, which is shown once with a copy button, and revokes keys. The key this dashboard signs in with is marked (its prefix matches), and revoking it signs out. The API refuses to revoke the last admin key, and the page shows why.

Runtime dependencies are only `react`, `react-dom` and `react-router`; keep it that way unless a feature clearly needs more.

## Production

`deploy/docker/Dockerfile` (target `web`) builds the app and serves it with unprivileged nginx on port 8081, see [deploy/web/default.conf.template](../deploy/web/default.conf.template):

- `/api/` and `/healthz` are proxied to `API_UPSTREAM` (default `http://api:8080`), so the browser sees one origin and the API needs no CORS.
- `Content-Security-Policy: default-src 'self'`: no inline or third-party scripts. The build inlines no assets (`assetsInlineLimit: 0`) for this reason; do not add inline scripts or styles.
- Hashed files under `/assets/` are cached for a year, `index.html` is never cached, unknown paths fall back to `index.html` for client-side routes.
