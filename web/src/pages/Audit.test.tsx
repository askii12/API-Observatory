import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { AuditEvent } from "../api/types";
import { App } from "../App";
import { fakeFetch, renderApp, VALID_KEY } from "../test-utils";
import { AUDIT_PAGE_SIZE, describeAction } from "./Audit";

const event = (overrides: Partial<AuditEvent>): AuditEvent => ({
  id: "e1",
  occurred_at: "2026-12-20T10:00:00Z",
  actor: "api_key",
  actor_key_id: "k1",
  actor_key_name: "ops",
  action: "monitor.update",
  target_type: "monitor",
  target_id: "m1",
  target_name: "Checkout API",
  fields: ["enabled", "url"],
  request_id: "r1",
  ...overrides,
});

const events = [
  event({}),
  event({ id: "e2", action: "monitor.delete", target_id: "gone", target_name: "Old API", fields: [] }),
  event({
    id: "e3",
    actor: "cli",
    actor_key_id: null,
    actor_key_name: null,
    action: "api_key.create",
    target_type: "api_key",
    target_id: "k1",
    target_name: "ops",
    fields: [],
    request_id: null,
  }),
];

const monitor = { id: "m1", name: "Checkout API" };

function routes(data: AuditEvent[] = events) {
  return fakeFetch({
    "/api/v1/api-keys": [],
    "/api/v1/monitors": [monitor],
    "/api/v1/notification-channels": [],
    "/api/v1/maintenance-windows": { data: [], limit: 100, offset: 0 },
    "/api/v1/audit-events": (url: URL) => ({
      status: 200,
      body: { data, limit: Number(url.searchParams.get("limit")), offset: Number(url.searchParams.get("offset")) },
    }),
  });
}

describe("describeAction", () => {
  it("names the verb", () => {
    expect(describeAction("notification_channel.update")).toBe("Updated");
    expect(describeAction("api_key.create")).toBe("Created");
    expect(describeAction("monitor.delete")).toBe("Deleted");
  });
});

describe("audit page", () => {
  it("lists changes with field names and links only to targets that exist", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(<App />, routes(), "/audit");

    const all = await screen.findAllByRole("row");
    // Header plus three events.
    expect(all).toHaveLength(4);
    const rows = all as [HTMLElement, HTMLElement, HTMLElement, HTMLElement];
    expect(within(rows[1]).getByRole("link", { name: "Checkout API" })).toHaveAttribute("href", "/monitors/m1");
    expect(within(rows[1]).getByText("enabled, url")).toBeInTheDocument();
    expect(within(rows[1]).getByText("ops")).toBeInTheDocument();
    // A deleted monitor keeps its name, without a link.
    expect(within(rows[2]).getByText("Old API")).toBeInTheDocument();
    expect(within(rows[2]).queryByRole("link")).toBeNull();
    expect(within(rows[3]).getByText("Command line")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Older" })).toBeNull();
  });

  it("filters by target type and pages back", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const full = Array.from({ length: AUDIT_PAGE_SIZE }, (_, i) => event({ id: `e${i}` }));
    const fetchFn = routes(full);
    renderApp(<App />, fetchFn, "/audit");

    await user.selectOptions(await screen.findByLabelText("Target"), "notification_channel");
    await user.click(await screen.findByRole("button", { name: "Older" }));

    await waitFor(() => {
      const last = fetchFn.calls.filter((c) => c.url.pathname === "/api/v1/audit-events").at(-1)!;
      expect(last.url.searchParams.get("target_type")).toBe("notification_channel");
      expect(last.url.searchParams.get("offset")).toBe(String(AUDIT_PAGE_SIZE));
    });
  });

  it("is in the navigation for admins only", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const viewer = fakeFetch({
      "/api/v1/api-keys": () => ({ status: 403, body: { error: "insufficient role" } }),
      "/api/v1/monitors": [],
    });
    renderApp(<App />, viewer, "/");
    await screen.findByRole("link", { name: "Monitors" });
    expect(screen.queryByRole("link", { name: "Audit" })).toBeNull();
  });
});
