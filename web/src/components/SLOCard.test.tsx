import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { Monitor, SLOReport } from "../api/types";
import { App } from "../App";
import { parseSLOTarget, validateMonitor, DEFAULTS } from "../pages/MonitorForm";
import { fakeFetch, renderApp, VALID_KEY } from "../test-utils";
import { budgetText, burnLevel, formatBurnRate } from "./SLOCard";

const monitor: Monitor = {
  id: "m1",
  name: "payments",
  url: "https://payments.example.com",
  interval_seconds: 60,
  timeout_ms: 5000,
  enabled: true,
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
  slo_target: 99.5,
  public: false,
  public_name: null,
  next_run_at: "2026-12-10T12:00:00Z",
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

function report(overrides: Partial<SLOReport> = {}): SLOReport {
  return {
    monitor_id: "m1",
    target: 99.5,
    window: "672h0m0s",
    window_start: "2026-11-13T12:00:00Z",
    window_end: "2026-12-11T12:00:00Z",
    data_from: "2026-11-13T12:00:30Z",
    total_checks: 1000,
    failed_checks: 2,
    availability: 99.8,
    error_budget: { allowed_failures: 5, remaining_failures: 3, remaining_ratio: 0.6 },
    burn_rates: [
      { period: "1h0m0s", total_checks: 60, failed_checks: 9, burn_rate: 30 },
      { period: "6h0m0s", total_checks: 360, failed_checks: 3, burn_rate: 1.6666 },
      { period: "24h0m0s", total_checks: 1440, failed_checks: 0, burn_rate: 0 },
      { period: "72h0m0s", total_checks: 0, failed_checks: 0, burn_rate: null },
    ],
    ...overrides,
  };
}

const empty = { data: [], limit: 20, offset: 0 };

function detailRoutes(slo: SLOReport | (() => object), target: number | null = 99.5, incidents: object = empty) {
  return {
    "/api/v1/monitors/m1": { ...monitor, slo_target: target },
    "/api/v1/monitors/m1/results": empty,
    "/api/v1/monitors/m1/incidents": incidents,
    "/api/v1/monitors/m1/slo": slo,
  };
}

describe("SLO helpers", () => {
  it("formats and grades burn rates", () => {
    expect(formatBurnRate(null)).toBe("–");
    expect(formatBurnRate(0.5)).toBe("×0.50");
    expect(formatBurnRate(42.4)).toBe("×42");
    expect([null, 0.9, 1, 1.01, 14.4].map(burnLevel)).toEqual(["none", "ok", "ok", "warn", "bad"]);
  });

  it("describes the budget", () => {
    expect(budgetText(report())).toBe("60% of the error budget left: 2 of 5 allowed failed checks used.");
    expect(
      budgetText(report({ failed_checks: 9, error_budget: { allowed_failures: 4.5, remaining_failures: -4.5, remaining_ratio: -1 } })),
    ).toBe("Budget overspent: 9 failed checks against 4.5 allowed.");
    expect(budgetText(report({ error_budget: { allowed_failures: 0, remaining_failures: 0, remaining_ratio: null } }))).toBe(
      "No checks in the window yet.",
    );
  });

  it("validates the target like the API", () => {
    const base = { ...DEFAULTS, name: "x", url: "https://x.example.com" };
    for (const target of [null, 50, 99.9, 99.999]) expect(validateMonitor({ ...base, slo_target: target })).toEqual({});
    for (const target of [49.9, 100, 99.9999, NaN]) {
      expect(validateMonitor({ ...base, slo_target: target }).slo_target).toBeDefined();
    }
    expect(parseSLOTarget("  ")).toBeNull();
    expect(parseSLOTarget(" 99.9 ")).toBe(99.9);
    expect(parseSLOTarget("abc")).toBeNaN();
  });
});

describe("SLO on the monitor page", () => {
  it("shows availability, budget and burn rates", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(<App />, fakeFetch(detailRoutes(report())), "/monitors/m1");

    expect(await screen.findByText("99.80%")).toHaveClass("ok-text");
    expect(screen.getByText("99.5% of checks succeed over 28 days")).toBeInTheDocument();
    expect(screen.getByRole("meter", { name: "Error budget left" })).toHaveAttribute("aria-valuenow", "60");
    expect(screen.getByText("×30")).toBeInTheDocument();
    expect(screen.getByText("×30").closest(".burn")).toHaveClass("burn-bad");
    expect(screen.getByText("×1.67").closest(".burn")).toHaveClass("burn-warn");
    expect(screen.queryByText(/Only checks since/)).not.toBeInTheDocument();
  });

  it("warns when the window is not fully covered and the target is missed", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const slo = report({ data_from: "2026-12-04T12:00:00Z", availability: 99.1 });
    renderApp(<App />, fakeFetch(detailRoutes(slo)), "/monitors/m1");

    expect(await screen.findByText("99.10%")).toHaveClass("error-text");
    expect(screen.getByText(/Only checks since/)).toBeInTheDocument();
  });

  it("shows open burn-rate alerts without marking the monitor Down", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const incident = (id: string, kind: string, resolved: string | null) => ({
      id, monitor_id: "m1", kind, opened_at: "2026-12-11T10:00:00Z", resolved_at: resolved, failure_count: 5,
      last_error: `${kind} burn`,
    });
    const incidents = {
      data: [incident("a", "slo_burn_fast", null), incident("b", "slo_burn_slow", "2026-12-11T11:00:00Z"), incident("c", "down", "2026-12-11T11:00:00Z")],
      limit: 100,
      offset: 0,
    };
    renderApp(<App />, fakeFetch(detailRoutes(report(), 99.5, incidents)), "/monitors/m1");

    const alert = (await screen.findByText("SLO burn, fast", { selector: ".burn-alerts strong" })).closest("ul")!;
    expect(alert).toHaveAttribute("role", "alert");
    expect(alert).toHaveTextContent("SLO burn, fast");
    expect(alert).toHaveTextContent("slo_burn_fast burn");
    expect(alert).not.toHaveTextContent("slo_burn_slow");
    expect(screen.queryByText("Down", { selector: ".badge" })).not.toBeInTheDocument();
    expect(screen.getAllByText("SLO burn, slow").length).toBeGreaterThan(0); // in the incident list
  });

  it("does not ask for an SLO the monitor does not have", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const fetchFn = fakeFetch(detailRoutes(report(), null));
    renderApp(<App />, fetchFn, "/monitors/m1");

    await screen.findByRole("heading", { name: "payments" });
    expect(screen.queryByText("SLO")).not.toBeInTheDocument();
    expect(fetchFn.calls.some((call) => call.url.pathname.endsWith("/slo"))).toBe(false);
  });
});

describe("SLO target in the form", () => {
  it("sets, keeps and clears the target", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const bodies: unknown[] = [];
    const fetchFn = fakeFetch({
      "/api/v1/api-keys": [],
      ...detailRoutes(report()),
      "/api/v1/monitors/m1": (_url, init) => {
        if (init?.method === "PUT") bodies.push(JSON.parse(String(init.body)));
        return { status: 200, body: monitor };
      },
    });
    renderApp(<App />, fetchFn, "/monitors/m1/edit");

    const field = await screen.findByLabelText("SLO target (%)");
    expect(field).toHaveValue("99.5");

    await user.clear(field);
    await user.type(field, "100");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(screen.getByText(/From 50 to 99.999/)).toBeInTheDocument();
    expect(bodies).toHaveLength(0);

    await user.clear(field);
    await user.type(field, "99.95");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByRole("heading", { name: "payments" });
    expect(bodies[0]).toMatchObject({ slo_target: 99.95 });
  });

  it("sends null for an empty field", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const bodies: unknown[] = [];
    renderApp(
      <App />,
      fakeFetch({
        "/api/v1/api-keys": [],
        ...detailRoutes(report()),
        "/api/v1/monitors/m1": (_url, init) => {
          if (init?.method === "PUT") bodies.push(JSON.parse(String(init.body)));
          return { status: 200, body: monitor };
        },
      }),
      "/monitors/m1/edit",
    );

    await user.clear(await screen.findByLabelText("SLO target (%)"));
    await user.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByRole("heading", { name: "payments" });
    expect(bodies[0]).toMatchObject({ slo_target: null });
  });
});
