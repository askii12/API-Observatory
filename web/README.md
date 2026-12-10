# Web dashboard

Read-only React + TypeScript dashboard for API Observatory (ADR-0007): monitor list with current state, monitor detail with availability and latency charts, incidents and recent checks, and open incidents.

It is a client of the public API only and signs in with an API key. Use a `viewer` key; it is kept in `sessionStorage` until the tab closes, and any `401` (for example a revoked key) returns to the sign-in screen.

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
| `src/auth.tsx` | Sign-in state and the key in `sessionStorage` |
| `src/useApi.ts` | Loads data, refreshes it every 30 s, signs out on `401` |
| `src/pages/` | Monitor list, monitor detail, open incidents |
| `src/components/charts.tsx` | Availability and latency charts as plain SVG |

Runtime dependencies are only `react`, `react-dom` and `react-router`; keep it that way unless a feature clearly needs more.

## Production

`deploy/docker/Dockerfile` (target `web`) builds the app and serves it with unprivileged nginx on port 8081, see [deploy/web/default.conf.template](../deploy/web/default.conf.template):

- `/api/` and `/healthz` are proxied to `API_UPSTREAM` (default `http://api:8080`), so the browser sees one origin and the API needs no CORS.
- `Content-Security-Policy: default-src 'self'`: no inline or third-party scripts. The build inlines no assets (`assetsInlineLimit: 0`) for this reason; do not add inline scripts or styles.
- Hashed files under `/assets/` are cached for a year, `index.html` is never cached, unknown paths fall back to `index.html` for client-side routes.
