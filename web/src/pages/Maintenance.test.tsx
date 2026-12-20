import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { MaintenanceWindow, Monitor } from "../api/types";
import { App } from "../App";
import { fakeFetch, renderApp, VALID_KEY } from "../test-utils";
import { toLocalInput, toMaintenanceInput, validateMaintenance, type MaintenanceFields } from "./MaintenanceForm";

const now = new Date("2026-12-14T12:00:00Z");

describe("validateMaintenance", () => {
  const valid: MaintenanceFields = {
    title: "Database upgrade",
    startsAt: toLocalInput(new Date(now.getTime() - 3600_000)),
    endsAt: toLocalInput(new Date(now.getTime() + 3600_000)),
    monitorIds: ["m1"],
  };

  it("accepts a window that has started but not ended", () => {
    expect(validateMaintenance(valid, now)).toEqual({});
  });

  it("applies the API's limits", () => {
    expect(validateMaintenance({ ...valid, title: " " }, now).title).toBeDefined();
    // Characters, not bytes: 100 Cyrillic letters are allowed.
    expect(validateMaintenance({ ...valid, title: "ж".repeat(100) }, now).title).toBeUndefined();
    expect(validateMaintenance({ ...valid, title: "ж".repeat(101) }, now).title).toBeDefined();
    expect(validateMaintenance({ ...valid, endsAt: valid.startsAt }, now).endsAt).toBe("After the start.");
    const eightDays = toLocalInput(new Date(now.getTime() + 8 * 24 * 3600_000));
    expect(validateMaintenance({ ...valid, endsAt: eightDays }, now).endsAt).toBe("At most 7 days after the start.");
    const past = toLocalInput(new Date(now.getTime() - 60_000));
    expect(validateMaintenance({ ...valid, endsAt: past }, now).endsAt).toBe("Not in the past.");
    expect(validateMaintenance({ ...valid, startsAt: "" }, now).startsAt).toBeDefined();
    expect(validateMaintenance({ ...valid, monitorIds: [] }, now).monitorIds).toBeDefined();
  });

  it("sends local times as UTC", () => {
    const local = new Date(2026, 11, 14, 13, 30);
    const input = toMaintenanceInput({ ...valid, title: " Upgrade ", startsAt: toLocalInput(local) });
    expect(input.title).toBe("Upgrade");
    expect(input.starts_at).toBe(local.toISOString());
  });
});

function monitor(id: string, name: string): Monitor {
  return {
    id,
    name,
    url: `https://${name}.example.com`,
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
    slo_target: null,
    public: false,
    public_name: null,
    next_run_at: "2026-12-14T12:00:00Z",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
  };
}

function window(id: string, title: string, state: MaintenanceWindow["state"]): MaintenanceWindow {
  return {
    id,
    title,
    starts_at: "2026-12-14T10:00:00Z",
    ends_at: "2026-12-14T11:30:00Z",
    monitor_ids: ["m1", "gone"],
    state,
    created_at: "2026-12-13T00:00:00Z",
    updated_at: "2026-12-13T00:00:00Z",
  };
}

const monitors = [monitor("m1", "alpha"), monitor("m2", "beta")];

describe("maintenance pages", () => {
  it("lists windows by state; viewers cannot change them", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(
      <App />,
      fakeFetch({
        "/api/v1/api-keys": () => ({ status: 403, body: { error: "insufficient role" } }),
        "/api/v1/monitors": monitors,
        "/api/v1/maintenance-windows": {
          data: [window("w1", "Upgrade", "active"), window("w2", "Old move", "ended")],
          limit: 100,
          offset: 0,
        },
      }),
      "/maintenance",
    );

    expect(await screen.findByText("Upgrade")).toBeInTheDocument();
    expect(screen.getByText("Old move")).toBeInTheDocument();
    expect(screen.getByText("Nothing planned.")).toBeInTheDocument();
    expect(screen.getAllByText("alpha, deleted monitor")).toHaveLength(2);
    expect(screen.getAllByText("1 h 30 min")).toHaveLength(2);
    expect(screen.queryByRole("link", { name: "New window" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
  });

  it("lets an admin create a window", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const fetchFn = fakeFetch({
      "/api/v1/api-keys": [],
      "/api/v1/monitors": monitors,
      "/api/v1/maintenance-windows": (_url, init) =>
        init?.method === "POST"
          ? { status: 201, body: window("w3", "Network change", "upcoming") }
          : { status: 200, body: { data: [], limit: 100, offset: 0 } },
    });
    renderApp(<App />, fetchFn, "/maintenance/new");

    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Create window" }));
    expect(screen.getByText(/Required, at most 100 characters/)).toBeInTheDocument();
    expect(screen.getByText("Choose at least one monitor.")).toBeInTheDocument();

    await user.type(screen.getByLabelText("Title"), "Network change");
    await user.click(screen.getByLabelText("beta"));
    await user.click(screen.getByRole("button", { name: "Create window" }));

    await waitFor(() => expect(screen.getByRole("heading", { name: "Maintenance" })).toBeInTheDocument());
    const post = fetchFn.calls.find((c) => c.init?.method === "POST");
    const body = JSON.parse(String(post?.init?.body)) as Record<string, unknown>;
    expect(body.title).toBe("Network change");
    expect(body.monitor_ids).toEqual(["m2"]);
    expect(new Date(String(body.ends_at)).getTime() - new Date(String(body.starts_at)).getTime()).toBe(3600_000);
  });
});
