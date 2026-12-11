import { render } from "@testing-library/react";
import type { ReactElement } from "react";
import { MemoryRouter } from "react-router";
import { AuthProvider } from "./auth";

export const VALID_KEY = "obs_ABCDEFGHIJKLMNOPQRSTUVWXYZ";

type Handler = (url: URL, init?: RequestInit) => { status: number; body: unknown };

// fakeFetch answers requests by path from routes; unknown paths are 404.
// It records every call so tests can check headers.
export function fakeFetch(routes: Record<string, Handler | object>) {
  const calls: { url: URL; init?: RequestInit }[] = [];
  const fn = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), "http://localhost");
    calls.push({ url, init });
    const route = routes[url.pathname];
    if (route === undefined) {
      return new Response(JSON.stringify({ error: "not found" }), { status: 404 });
    }
    const { status, body } =
      typeof route === "function" ? (route as Handler)(url, init) : { status: 200, body: route };
    // 204 must have no body.
    return new Response(status === 204 ? null : JSON.stringify(body), { status });
  }) as typeof fetch;
  return Object.assign(fn, { calls });
}

export function renderApp(ui: ReactElement, fetchFn: typeof fetch, path = "/") {
  return render(
    <AuthProvider fetchFn={fetchFn}>
      <MemoryRouter initialEntries={[path]}>{ui}</MemoryRouter>
    </AuthProvider>,
  );
}
