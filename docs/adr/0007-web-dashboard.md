# ADR-0007: Web dashboard as a static React app behind its own container

- Status: Accepted
- Date: 2026-12-10

Decided with the project owner: a separate container serves the dashboard, Node.js runs in Docker during development, and the API key lives in `sessionStorage`.

## Context

M5 calls for a React + TypeScript dashboard: monitor list, monitor detail with availability and latency charts, history. The API already exposes everything needed, including `/api/v1/monitors/{id}/analytics`, and requires an API key on every request (ADR-0006). There are no user accounts yet.

Constraints:

- The Go build and its tests must not depend on Node.js or npm.
- Node.js is not installed on the development machine; Docker is.
- An API key in the browser can be stolen by any script that runs on the page.

## Decision

### Layout

The dashboard lives in `web/`: Vite, React and TypeScript, built to static files. It is a client of the public API only: no endpoints are added for it, and it sees the same data and roles as any other key.

Dependencies stay few: `react`, `react-dom` and `react-router` at runtime; Vite, TypeScript, Vitest and Testing Library for development. Charts are drawn as plain SVG components: two chart types (availability per bucket, latency percentiles over time) do not justify a charting library and its dependency tree.

### Serving

A separate image (`deploy/docker/Dockerfile`, target `web`) builds the app with `node:22-alpine` and serves it with unprivileged nginx on port 8081:

- `/` serves the app; unknown paths fall back to `index.html` so client-side routes survive a reload.
- `/api/` and `/healthz` are proxied to the API, so the browser sees one origin: no CORS on the API, and no API address baked into the build.
- Strict headers on every response: `Content-Security-Policy: default-src 'self'; frame-ancestors 'none'` (no inline or third-party scripts), `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`. Hashed assets are cached for a year; `index.html` is not cached.

The API is unchanged and can still be called directly; the dashboard is optional.

In development the Vite dev server runs in a `node:22-alpine` container and proxies `/api` to the API on the host (`host.docker.internal:8080`), so the setup is the same as in production: one origin, no CORS.

### API key in the browser

- The user pastes a key on a sign-in screen. The dashboard checks it with `GET /api/v1/monitors` and keeps it in `sessionStorage`: it is gone when the tab closes, and other tabs do not see it.
- Any `401` clears the key and returns to sign-in (revoked key). A `403` shows "your key does not allow this" and keeps the key.
- The key is sent only in the `Authorization` header, never in URLs.
- The CSP above is the main protection: with no inline or third-party scripts, a stolen key needs an XSS bug in the app's own code. React escapes rendered text, and the app does not use `dangerouslySetInnerHTML`.

### Scope of the first step

Read-only views, which a `viewer` key can use: monitor list with current state, monitor detail (analytics charts for 24 h and 7 d, recent results, incidents), open incidents. Creating and editing monitors and channels comes in a later step.

## Consequences

- Deployments get a third image; Compose starts it in the `app` profile.
- CI gains a job that type-checks, tests and builds `web/` in `node:22-alpine`.
- Keys pasted into the dashboard should be `viewer` keys unless the user needs admin actions; the sign-in screen says so.
- User accounts and cookie sessions, when they come, replace the key paste without changing the views.
