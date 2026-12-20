import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { Monitor, ProbeResult } from "./api/types";
import { App } from "./App";
import { fakeFetch, renderApp, VALID_KEY } from "./test-utils";

function monitor(id: string, name: string, enabled = true): Monitor {
  return {
    id,
    name,
    url: `https://${name}.example.com`,
    interval_seconds: 60,
    timeout_ms: 5000,
    enabled,
    alerts_enabled: true,
    failure_threshold: 3,
    recovery_threshold: 1,
    tls_expiry_days: 14,
    expected_status_codes: [],
    body_contains: null,
    method: "GET",
    headers: [],
    tags: [],
    status_group: null,
    reminder_minutes: 0,
    slo_target: null,
    public: false,
    public_name: null,
    next_run_at: "2026-12-10T12:00:00Z",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  };
}

function result(monitorId: string, status: ProbeResult["status"], location = "default", id = `r-${monitorId}`): ProbeResult {
  return { id, monitor_id: monitorId, status, status_code: 200, latency_ms: 120, checked_at: new Date().toISOString(), location, maintenance: false };
}

const monitors = [monitor("m1", "alpha"), monitor("m2", "beta"), monitor("m3", "gamma", false), monitor("m4", "delta")];

const routes = {
  "/api/v1/monitors": monitors,
  "/api/v1/incidents": {
    data: [{ id: "i1", monitor_id: "m2", kind: "down", opened_at: "2026-12-10T10:00:00Z", resolved_at: null, failure_count: 3, last_error: "connection refused" }],
    limit: 100,
    offset: 0,
  },
  "/api/v1/monitors/m1/results": { data: [result("m1", "success")], limit: 1, offset: 0 },
  "/api/v1/monitors/m2/results": { data: [result("m2", "failure")], limit: 1, offset: 0 },
  "/api/v1/monitors/m3/results": { data: [], limit: 1, offset: 0 },
  "/api/v1/monitors/m4/results": { data: [result("m4", "failure")], limit: 1, offset: 0 },
};

describe("App", () => {
  it("acknowledges an open incident, as an admin", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const incident = {
      id: "i9", monitor_id: "m2", kind: "down", opened_at: "2026-12-10T10:00:00Z", resolved_at: null, failure_count: 3, last_error: null,
      acknowledged_at: null as string | null, acknowledged_by: null as { key_id: string; name: string } | null,
    };
    const fetchFn = fakeFetch({
      ...routes,
      "/api/v1/api-keys": { data: [] },
      "/api/v1/incidents": () => ({ status: 200, body: { data: [incident], limit: 100, offset: 0 } }),
      "/api/v1/incidents/i9/acknowledge": () => {
        Object.assign(incident, { acknowledged_at: new Date().toISOString(), acknowledged_by: { key_id: "k1", name: "ops" } });
        return { status: 200, body: incident };
      },
    });
    renderApp(<App />, fetchFn, "/incidents");

    await user.click(await screen.findByRole("button", { name: "Acknowledge" }));
    expect(await screen.findByText(/Acknowledged by ops/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Acknowledge" })).not.toBeInTheDocument();
    expect(fetchFn.calls.some((c) => c.init?.method === "POST" && c.url.pathname === "/api/v1/incidents/i9/acknowledge")).toBe(true);
  });

  it("does not offer acknowledging to viewers", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(<App />, fakeFetch({ ...routes, "/api/v1/api-keys": () => ({ status: 403, body: { error: "insufficient role" } }) }), "/incidents");
    expect(await screen.findByText("connection refused")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Acknowledge" })).not.toBeInTheDocument();
  });

  it("filters monitors by tag through the URL", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const tagged = [{ ...monitor("m1", "alpha"), tags: ["env:prod", "team:payments"] }, { ...monitor("m2", "beta"), tags: ["env:prod"] }];
    const fetchFn = fakeFetch({
      ...routes,
      "/api/v1/monitors": (url: URL) => {
        const want = url.searchParams.getAll("tag");
        return { status: 200, body: tagged.filter((m) => want.every((tag) => m.tags.includes(tag))) };
      },
    });
    renderApp(<App />, fetchFn, "/?tag=env:prod");

    expect(await screen.findByRole("link", { name: "beta" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Remove env:prod from the filter" })).toBeInTheDocument();

    // Clicking a tag narrows the filter; every tag must match.
    await user.click(screen.getByRole("button", { name: "team:payments" }));
    await waitFor(() => expect(screen.queryByRole("link", { name: "beta" })).not.toBeInTheDocument());
    expect(screen.getByRole("link", { name: "alpha" })).toBeInTheDocument();
    const last = fetchFn.calls.filter((c) => c.url.pathname === "/api/v1/monitors").at(-1)!;
    expect(last.url.searchParams.getAll("tag")).toEqual(["env:prod", "team:payments"]);

    await user.click(screen.getByRole("button", { name: "Clear" }));
    expect(await screen.findByRole("link", { name: "beta" })).toBeInTheDocument();
  });

  it("signs in with a key and lists monitors, problems first", async () => {
    const user = userEvent.setup();
    renderApp(<App />, fakeFetch(routes));

    await user.type(screen.getByLabelText("API key"), VALID_KEY);
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    const rows = await screen.findAllByRole("row");
    const summary = rows.slice(1).map((row) => {
      const cells = within(row).getAllByRole("cell");
      return `${cells[1]!.textContent}:${cells[0]!.textContent}`;
    });
    expect(summary).toEqual(["beta:Down", "delta:Failing", "alpha:Up", "gamma:Paused"]);
    expect(sessionStorage.getItem("observatory.apiKey")).toBe(VALID_KEY);
  });

  it("does not mark a monitor Down for a burn-rate incident", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const burning = { id: "i2", monitor_id: "m1", kind: "slo_burn_fast", opened_at: "2026-12-10T10:00:00Z", resolved_at: null, failure_count: 5, last_error: "burn rate" };
    renderApp(<App />, fakeFetch({ ...routes, "/api/v1/incidents": { data: [burning], limit: 100, offset: 0 } }));

    const rows = await screen.findAllByRole("row");
    const alpha = rows.find((row) => within(row).queryByText("alpha"));
    expect(within(alpha!).getByText("Up")).toBeInTheDocument();
  });

  it("rejects a key the API does not accept", async () => {
    const user = userEvent.setup();
    renderApp(<App />, fakeFetch({ "/api/v1/monitors": () => ({ status: 401, body: { error: "authentication required" } }) }));

    await user.type(screen.getByLabelText("API key"), VALID_KEY);
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("not accepted");
    expect(sessionStorage.getItem("observatory.apiKey")).toBeNull();
  });

  it("refuses text that is not a key without calling the API", async () => {
    const user = userEvent.setup();
    const fetchFn = fakeFetch(routes);
    renderApp(<App />, fetchFn);

    await user.type(screen.getByLabelText("API key"), "hunter2");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("does not look like an API key");
    expect(fetchFn.calls).toHaveLength(0);
  });

  it("signs out when the key is revoked", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(<App />, fakeFetch({ "/api/v1/monitors": () => ({ status: 401, body: { error: "authentication required" } }) }));

    expect(await screen.findByLabelText("API key")).toBeInTheDocument();
    expect(sessionStorage.getItem("observatory.apiKey")).toBeNull();
  });

  it("keeps the key and explains a 403", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(<App />, fakeFetch({ ...routes, "/api/v1/incidents": () => ({ status: 403, body: { error: "insufficient role" } }) }), "/incidents");

    expect(await screen.findByRole("alert")).toHaveTextContent("does not allow this");
    expect(sessionStorage.getItem("observatory.apiKey")).toBe(VALID_KEY);
  });

  it("shows a monitor with its analytics, incidents and checks", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const fetchFn = fakeFetch({
      "/api/v1/monitors/m2": monitor("m2", "beta"),
      "/api/v1/monitors/m2/results": { data: [{ ...result("m2", "failure"), status_code: undefined, error_message: "timeout" }], limit: 20, offset: 0 },
      "/api/v1/monitors/m2/incidents": routes["/api/v1/incidents"],
      "/api/v1/monitors/m2/analytics": {
        metrics: { monitor_id: "m2", from: "", to: "", total_checks: 10, success_checks: 7, failed_checks: 3, success_rate: 70, latency: { sample_count: 10, average_ms: 100, min_ms: 50, max_ms: 300, p50_ms: 90, p95_ms: 250, p99_ms: 290 } },
        availability_timeline: [{ from: "2026-12-10T00:00:00Z", to: "", total_checks: 10, success_checks: 7, failed_checks: 3, availability_rate: 70 }],
        latency_timeline: [{ from: "2026-12-10T00:00:00Z", to: "", sample_count: 10, average_ms: 100, min_ms: 50, max_ms: 300, p50_ms: 90, p95_ms: 250, p99_ms: 290 }],
        bucket: "15m0s",
      },
    });
    renderApp(<App />, fetchFn, "/monitors/m2");

    expect(await screen.findByRole("heading", { name: "beta" })).toBeInTheDocument();
    expect(screen.getByText("Down", { selector: ".badge" })).toBeInTheDocument();
    expect(await screen.findByText("70.00%")).toBeInTheDocument();
    expect(screen.getByText("90 ms / 250 ms")).toBeInTheDocument();
    expect(screen.getByText("timeout")).toBeInTheDocument();
    expect(screen.getAllByText("connection refused").length).toBeGreaterThan(0);

    await userEvent.setup().click(screen.getByRole("button", { name: "7 days" }));
    await waitFor(() =>
      expect(fetchFn.calls.some((call) => call.url.searchParams.get("bucket") === "1h")).toBe(true),
    );
  });

  it("shows an open latency anomaly above the latency chart, not as Down", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const anomaly = {
      id: "i9", monitor_id: "m1", kind: "latency_anomaly", opened_at: new Date().toISOString(), resolved_at: null,
      failure_count: 15, last_error: "median latency 850 ms over 15m, usual 120 ms (σ 15 ms)",
    };
    renderApp(
      <App />,
      fakeFetch({
        "/api/v1/monitors/m1": monitor("m1", "alpha"),
        "/api/v1/monitors/m1/results": { data: [result("m1", "success")], limit: 20, offset: 0 },
        "/api/v1/monitors/m1/incidents": { data: [anomaly], limit: 100, offset: 0 },
        "/api/v1/monitors/m1/analytics": {
          metrics: { monitor_id: "m1", from: "", to: "", total_checks: 0, success_checks: 0, failed_checks: 0, success_rate: null, latency: null },
          availability_timeline: [],
          latency_timeline: [],
          bucket: "15m0s",
        },
      }),
      "/monitors/m1",
    );

    const notice = await screen.findByRole("status");
    expect(notice).toHaveTextContent("Latency anomaly");
    expect(notice).toHaveTextContent("usual 120 ms");
    expect(screen.getByText("Up", { selector: ".badge" })).toBeInTheDocument();
  });

  it("shows each location's state and the location of each check when there are several", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const now = new Date().toISOString();
    renderApp(
      <App />,
      fakeFetch({
        "/api/v1/monitors/m1": monitor("m1", "alpha"),
        "/api/v1/monitors/m1/results": { data: [result("m1", "failure", "eu-west", "r1"), result("m1", "success", "us-east", "r2")], limit: 20, offset: 0 },
        "/api/v1/monitors/m1/incidents": { data: [], limit: 10, offset: 0 },
        "/api/v1/monitors/m1/locations": {
          data: [
            { location: "eu-west", down: true, last_check: { status: "failure", latency_ms: 5000, checked_at: now } },
            { location: "us-east", down: false, last_check: { status: "success", latency_ms: 95, checked_at: now } },
          ],
        },
      }),
      "/monitors/m1",
    );

    const heading = await screen.findByRole("heading", { name: "Locations" });
    const rows = heading.nextElementSibling!.querySelectorAll("tbody tr");
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent("eu-west");
    expect(rows[0]).toHaveTextContent("Down");
    expect(rows[1]).toHaveTextContent("Up");
    expect(rows[1]).toHaveTextContent("95 ms");
    // The locations table and the recent checks both have the column.
    expect(screen.getAllByRole("columnheader", { name: "Location" })).toHaveLength(2);
    // Down in one of two locations is not a majority: the monitor is not Down.
    expect(screen.queryByText("Down", { selector: ".badge" })).not.toBeInTheDocument();
  });

  it("lets an admin write an AI summary of an incident and shows it", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const incident = {
      id: "i7", monitor_id: "m1", kind: "down", opened_at: "2026-12-10T10:00:00Z", resolved_at: "2026-12-10T10:12:00Z",
      failure_count: 3, last_error: "connection refused", summary: null as string | null, summary_model: null as string | null,
      summary_created_at: null as string | null,
    };
    const fetchFn = fakeFetch({
      "/api/v1/api-keys": { data: [] },
      "/api/v1/monitors/m1": monitor("m1", "alpha"),
      "/api/v1/monitors/m1/results": { data: [result("m1", "success")], limit: 20, offset: 0 },
      "/api/v1/monitors/m1/incidents": () => ({ status: 200, body: { data: [incident], limit: 10, offset: 0 } }),
      "/api/v1/incidents/i7/summary": () => {
        Object.assign(incident, { summary: "eu-west refused connections for 12 minutes.", summary_model: "claude-opus-5-5", summary_created_at: new Date().toISOString() });
        return { status: 200, body: incident };
      },
    });
    renderApp(<App />, fetchFn, "/monitors/m1");

    await user.click(await screen.findByRole("button", { name: "Summarise" }));
    expect(await screen.findByText(/eu-west refused connections for 12 minutes\./)).toBeInTheDocument();
    expect(screen.getByText(/AI summary, claude-opus-5-5/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Summarise again" })).toBeInTheDocument();
    const post = fetchFn.calls.find((c) => c.url.pathname === "/api/v1/incidents/i7/summary");
    expect(post?.init?.method).toBe("POST");
  });

  it("shows a summary error, such as summaries not being configured", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    renderApp(
      <App />,
      fakeFetch({
        "/api/v1/api-keys": { data: [] },
        "/api/v1/monitors/m1": monitor("m1", "alpha"),
        "/api/v1/monitors/m1/results": { data: [], limit: 20, offset: 0 },
        "/api/v1/monitors/m1/incidents": {
          data: [{ id: "i8", monitor_id: "m1", kind: "down", opened_at: "2026-12-10T10:00:00Z", resolved_at: null, failure_count: 3, last_error: null, summary: null, summary_model: null, summary_created_at: null }],
          limit: 10,
          offset: 0,
        },
        "/api/v1/incidents/i8/summary": () => ({ status: 503, body: { error: "AI summaries are not configured" } }),
      }),
      "/monitors/m1",
    );

    await user.click(await screen.findByRole("button", { name: "Summarise" }));
    expect(await screen.findByText(/AI summaries are not configured/)).toBeInTheDocument();
  });

  it("reports an unknown monitor", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(<App />, fakeFetch({}), "/monitors/missing");
    expect(await screen.findByText("Monitor not found.")).toBeInTheDocument();
  });
});
