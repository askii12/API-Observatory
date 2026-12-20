import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { StatusDay, StatusPage } from "../api/types";
import { App } from "../App";
import { fakeFetch, renderApp } from "../test-utils";
import { dayClass, groupMonitors } from "./Status";

function days(last: Partial<StatusDay> = {}): StatusDay[] {
  return Array.from({ length: 90 }, (_, i) => ({
    date: `d${i}`,
    checks: i < 30 ? 0 : 100,
    failures: 0,
    availability: i < 30 ? null : 1,
    ...(i === 89 ? last : {}),
  }));
}

const page: StatusPage = {
  status: "partial_outage",
  updated_at: "2026-12-13T10:00:00Z",
  monitors: [
    { name: "API", group: null, status: "down", uptime: 0.9512, days: days({ checks: 100, failures: 50, availability: 0.5 }) },
    { name: "Website", group: null, status: "operational", uptime: 1, days: days() },
  ],
  incidents: [
    { monitor: "API", opened_at: "2026-12-13T09:00:00Z", resolved_at: null },
    { monitor: "Website", opened_at: "2026-12-10T09:00:00Z", resolved_at: "2026-12-10T09:12:00Z" },
  ],
  maintenance: [],
};

describe("status page", () => {
  it("is shown without an API key, and sends none", async () => {
    sessionStorage.clear();
    const fetchFn = fakeFetch({ "/api/v1/status": page });
    renderApp(<App />, fetchFn, "/status");

    expect(await screen.findByRole("status")).toHaveTextContent("Partial outage");
    expect(screen.queryByLabelText("API key")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Dashboard" })).not.toBeInTheDocument();
    expect(screen.getByText("Down")).toBeInTheDocument();
    expect(screen.getByText("95.12% uptime")).toBeInTheDocument();

    const bars = screen.getByRole("list", { name: "API, availability per day over 90 days" });
    expect(bars.children).toHaveLength(90);
    expect(screen.getByLabelText("d89: 50.00% (50 of 100 checks failed)")).toHaveClass("bad");
    expect(screen.getAllByLabelText(/: no data$/)).toHaveLength(60);

    expect(screen.getByText("ongoing")).toBeInTheDocument();
    expect(screen.getByText(/for 12 min/)).toBeInTheDocument();
    const headers = new Headers(fetchFn.calls[0]?.init?.headers);
    expect(headers.has("Authorization")).toBe(false);
  });

  it("says when no monitor is public, and reports errors", async () => {
    renderApp(<App />, fakeFetch({ "/api/v1/status": { ...page, status: "operational", monitors: [], incidents: [] } }), "/status");
    expect(await screen.findByText("No services are listed yet.")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("All systems operational");
  });

  it("shows maintenance windows and the maintenance state", async () => {
    const withMaintenance: StatusPage = {
      ...page,
      monitors: [{ name: "API", group: null, status: "maintenance", uptime: 1, days: days() }],
      maintenance: [
        { title: "Database upgrade", starts_at: "2026-12-13T09:30:00Z", ends_at: "2026-12-13T11:00:00Z", monitors: ["API"] },
        { title: "Network change", starts_at: "2026-12-14T09:30:00Z", ends_at: "2026-12-14T10:00:00Z", monitors: ["API", "Website"] },
      ],
    };
    renderApp(<App />, fakeFetch({ "/api/v1/status": withMaintenance }), "/status");
    expect(await screen.findByText("Scheduled maintenance")).toBeInTheDocument();
    expect(screen.getByText(/Database upgrade \(API\): in progress, until/)).toBeInTheDocument();
    expect(screen.getByText(/Network change \(API, Website\): /)).not.toHaveTextContent("in progress");
    expect(screen.getByText("Maintenance", { selector: ".state" })).toBeInTheDocument();
  });

  it("reports an API failure", async () => {
    renderApp(<App />, fakeFetch({ "/api/v1/status": () => ({ status: 500, body: { error: "failed to read status" } }) }), "/status");
    expect(await screen.findByText(/failed to read status/)).toBeInTheDocument();
  });

  it("colours days by availability", () => {
    const day = (availability: number | null) => ({ date: "d", checks: 1, failures: 0, availability });
    expect(dayClass(day(null))).toBe("day none");
    expect(dayClass(day(1))).toBe("day ok");
    expect(dayClass(day(0.995))).toBe("day warn");
    expect(dayClass(day(0.98))).toBe("day bad");
  });
});

describe("status page groups", () => {
  it("splits the ordered monitors into runs of one group", () => {
    const m = (name: string, group: string | null) => ({ name, group, status: "operational" as const, uptime: 1, days: [] });
    expect(groupMonitors([m("a", "API"), m("b", "API"), m("c", "Web"), m("d", null)]).map((g) => [g.group, g.monitors.length])).toEqual([
      ["API", 2],
      ["Web", 1],
      [null, 1],
    ]);
  });

  it("draws headings only when there is more than one group", async () => {
    sessionStorage.clear();
    const grouped = {
      ...page,
      monitors: [{ ...page.monitors[0]!, group: "API" }, page.monitors[1]!],
    };
    renderApp(<App />, fakeFetch({ "/api/v1/status": grouped }), "/status");
    expect(await screen.findByRole("heading", { name: "API" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Other services" })).toBeInTheDocument();
  });

  it("draws no headings without groups", async () => {
    sessionStorage.clear();
    renderApp(<App />, fakeFetch({ "/api/v1/status": page }), "/status");
    await screen.findByRole("status");
    expect(screen.queryByRole("heading", { name: "Other services" })).not.toBeInTheDocument();
  });
});
