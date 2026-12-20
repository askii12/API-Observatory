import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Monitor } from "../api/types";
import { App } from "../App";
import { fakeFetch, renderApp, VALID_KEY } from "../test-utils";
import { DEFAULTS, headerInputs, parseStatusCodes, parseTags, validateHeaders, validateMonitor } from "./MonitorForm";

const existing: Monitor = {
  id: "m1",
  name: "payments",
  url: "https://payments.example.com",
  interval_seconds: 120,
  timeout_ms: 3000,
  enabled: true,
  alerts_enabled: false,
  failure_threshold: 5,
  recovery_threshold: 2,
  tls_expiry_days: 7,
  expected_status_codes: [],
  body_contains: null,
  method: "GET",
  headers: [{ name: "Authorization" }, { name: "X-Tenant" }],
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

const empty = { data: [], limit: 20, offset: 0 };
const admin = { "/api/v1/api-keys": [] };
const viewer = { "/api/v1/api-keys": () => ({ status: 403, body: { error: "insufficient role" } }) };

function bodyOf(fetchFn: ReturnType<typeof fakeFetch>, method: string) {
  const call = fetchFn.calls.find((c) => c.init?.method === method);
  return call ? (JSON.parse(String(call.init?.body ?? "null")) as unknown) : undefined;
}

afterEach(() => vi.restoreAllMocks());

describe("validateMonitor", () => {
  it("accepts the defaults with a name and URL", () => {
    expect(validateMonitor({ ...DEFAULTS, name: "api", url: "https://example.com/health" })).toEqual({});
  });

  it("names each invalid field, with the API's limits", () => {
    const errors = validateMonitor({
      ...DEFAULTS,
      name: "   ",
      url: "ftp://example.com",
      interval_seconds: 29,
      timeout_ms: 30001,
      failure_threshold: 0,
      recovery_threshold: Number.NaN,
      tls_expiry_days: 366,
      expected_status_codes: [200, 600],
      body_contains: "a".repeat(257),
    });
    expect(Object.keys(errors).sort()).toEqual(
      [
        "body_contains",
        "expected_status_codes",
        "failure_threshold",
        "interval_seconds",
        "name",
        "recovery_threshold",
        "timeout_ms",
        "tls_expiry_days",
        "url",
      ].sort(),
    );
    expect(validateMonitor({ ...DEFAULTS, name: "x".repeat(121), url: "https://a.example" }).name).toBeDefined();
    expect(validateMonitor({ ...DEFAULTS, name: "x", url: "example.com" }).url).toBeDefined();
    // The public name counts characters, like the API.
    const valid = { ...DEFAULTS, name: "x", url: "https://a.example" };
    expect(validateMonitor({ ...valid, public_name: "я".repeat(100) })).toEqual({});
    expect(validateMonitor({ ...valid, public_name: "a".repeat(101) }).public_name).toBeDefined();
  });
});

describe("headers", () => {
  it("keeps stored values that were left empty and drops blank new rows", () => {
    expect(
      headerInputs([
        { name: "Authorization", value: "", original: "Authorization" },
        { name: "x-renamed", value: "", original: "X-Old" },
        { name: " Accept ", value: "application/json" },
        { name: "", value: "" },
      ]),
    ).toEqual([
      { name: "Authorization" },
      { name: "x-renamed", value: "" },
      { name: "Accept", value: "application/json" },
    ]);
  });

  it("validates like the API", () => {
    expect(validateHeaders([{ name: "Authorization" }, { name: "X-Key", value: "Bearer a b" }])).toBeUndefined();
    for (const bad of [
      [{ name: "Host", value: "x" }],
      [{ name: "accept-encoding", value: "gzip" }],
      [{ name: "X Key", value: "x" }],
      [{ name: "X-Key", value: "" }],
      [{ name: "X-Key", value: " x" }],
      [{ name: "X-Key", value: "ключ" }],
      [{ name: "X-Key", value: "a" }, { name: "x-key", value: "b" }],
      Array.from({ length: 11 }, (_, i) => ({ name: `X-${i}`, value: "v" })),
    ]) {
      expect(validateHeaders(bad), JSON.stringify(bad)).toBeDefined();
    }
    expect(validateMonitor({ ...DEFAULTS, name: "x", url: "https://a.example", method: "HEAD", body_contains: "ok" }).method).toBeDefined();
  });
});

describe("tags", () => {
  it("reads commas and spaces, without duplicates, sorted", () => {
    expect(parseTags(" team:payments, env/prod  env/prod,,")).toEqual(["env/prod", "team:payments"]);
    expect(parseTags("  ")).toEqual([]);
  });

  it("validates like the API", () => {
    const valid = { ...DEFAULTS, name: "x", url: "https://a.example" };
    expect(validateMonitor({ ...valid, tags: ["team:payments", "tier-1"], status_group: " API " })).toEqual({});
    for (const tags of [["Prod"], ["-prod"], ["x".repeat(33)], Array.from({ length: 11 }, (_, i) => `t${i}`)]) {
      expect(validateMonitor({ ...valid, tags }).tags, tags.join()).toBeDefined();
    }
    expect(validateMonitor({ ...valid, status_group: "g".repeat(61) }).status_group).toBeDefined();
    for (const minutes of [0, 15, 1440]) expect(validateMonitor({ ...valid, reminder_minutes: minutes }).reminder_minutes).toBeUndefined();
    for (const minutes of [14, 1441, -1, 1.5]) expect(validateMonitor({ ...valid, reminder_minutes: minutes }).reminder_minutes).toBeDefined();
  });
});

describe("parseStatusCodes", () => {
  it("reads commas and spaces, and keeps junk as NaN for validation", () => {
    expect(parseStatusCodes("")).toEqual([]);
    expect(parseStatusCodes(" 200, 204 ")).toEqual([200, 204]);
    expect(parseStatusCodes("200 301,302")).toEqual([200, 301, 302]);
    expect(parseStatusCodes("2xx")).toEqual([Number.NaN]);
    expect(validateMonitor({ ...DEFAULTS, name: "x", url: "https://a.example", expected_status_codes: [Number.NaN] }).expected_status_codes).toBeDefined();
  });
});

describe("monitor management", () => {
  it("hides changes from viewer keys", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const fetchFn = fakeFetch({ ...viewer, "/api/v1/monitors": [existing], "/api/v1/incidents": empty, "/api/v1/monitors/m1/results": empty });
    renderApp(<App />, fetchFn);

    expect(await screen.findByRole("link", { name: "payments" })).toBeInTheDocument();
    await waitFor(() => expect(fetchFn.calls.some((c) => c.url.pathname === "/api/v1/api-keys")).toBe(true));
    expect(screen.queryByRole("link", { name: "New monitor" })).not.toBeInTheDocument();
  });

  it("creates a monitor and opens it", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/monitors": (_url, init) =>
        init?.method === "POST"
          ? { status: 201, body: { ...existing, id: "m9", name: "search" } }
          : { status: 200, body: [] },
      "/api/v1/incidents": empty,
      "/api/v1/monitors/m9": { ...existing, id: "m9", name: "search" },
      "/api/v1/monitors/m9/results": empty,
      "/api/v1/monitors/m9/incidents": empty,
    });
    renderApp(<App />, fetchFn);

    await user.click(await screen.findByRole("link", { name: "New monitor" }));
    await user.type(screen.getByLabelText("Name"), "  search ");
    await user.type(screen.getByLabelText("URL"), "https://search.example.com");
    await user.click(screen.getByRole("button", { name: "Create monitor" }));

    expect(await screen.findByRole("heading", { name: "search" })).toBeInTheDocument();
    expect(bodyOf(fetchFn, "POST")).toEqual({ ...DEFAULTS, name: "search", url: "https://search.example.com" });
  });

  it("publishes a monitor under a public name", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/monitors": (_url, init) =>
        init?.method === "POST" ? { status: 201, body: { ...existing, id: "m9" } } : { status: 200, body: [] },
      "/api/v1/incidents": empty,
      "/api/v1/monitors/m9": { ...existing, id: "m9", public: true, public_name: "Payments" },
      "/api/v1/monitors/m9/results": empty,
      "/api/v1/monitors/m9/incidents": empty,
    });
    renderApp(<App />, fetchFn, "/monitors/new");

    await user.type(await screen.findByLabelText("Name"), "payments-internal");
    await user.type(screen.getByLabelText("URL"), "https://payments.example.com");
    await user.click(screen.getByLabelText(/Public: show on the status page/));
    await user.type(screen.getByLabelText("Public name"), " Payments ");
    await user.type(screen.getByLabelText("Status page group"), " API ");
    await user.type(screen.getByLabelText("Tags"), "team:payments env:prod");
    await user.click(screen.getByRole("button", { name: "Create monitor" }));

    expect(await screen.findByRole("link", { name: "Public: Payments" })).toHaveAttribute("href", "/status");
    expect(bodyOf(fetchFn, "POST")).toMatchObject({
      public: true,
      public_name: "Payments",
      status_group: "API",
      tags: ["env:prod", "team:payments"],
    });
  });

  it("does not send an invalid form", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const fetchFn = fakeFetch({ ...admin });
    renderApp(<App />, fetchFn, "/monitors/new");

    await user.type(await screen.findByLabelText("URL"), "not a url");
    await user.clear(screen.getByLabelText("Interval (s)"));
    await user.type(screen.getByLabelText("Interval (s)"), "10");
    await user.click(screen.getByRole("button", { name: "Create monitor" }));

    expect(screen.getByLabelText("Name")).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByText("An absolute http:// or https:// URL.")).toBeInTheDocument();
    expect(screen.getByText("From 30 to 86400 seconds.")).toBeInTheDocument();
    expect(bodyOf(fetchFn, "POST")).toBeUndefined();
  });

  it("shows the API's error when it refuses the monitor", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    renderApp(
      <App />,
      fakeFetch({ ...admin, "/api/v1/monitors": () => ({ status: 400, body: { error: "invalid monitor fields" } }) }),
      "/monitors/new",
    );

    await user.type(await screen.findByLabelText("Name"), "x");
    await user.type(screen.getByLabelText("URL"), "https://x.example.com");
    await user.click(screen.getByRole("button", { name: "Create monitor" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("invalid monitor fields");
  });

  it("edits a monitor and sends every field", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/monitors/m1": (_url, init) => ({
        status: 200,
        body: init?.method === "PUT" ? { ...existing, ...JSON.parse(String(init.body)) } : existing,
      }),
      "/api/v1/monitors/m1/results": empty,
      "/api/v1/monitors/m1/incidents": empty,
    });
    renderApp(<App />, fetchFn, "/monitors/m1/edit");

    const timeout = await screen.findByLabelText("Timeout (ms)");
    expect(timeout).toHaveValue(3000);
    await user.clear(timeout);
    await user.type(timeout, "8000");
    await user.type(screen.getByLabelText("Expected status codes"), "204, 200 204");
    await user.type(screen.getByLabelText("Response must contain"), ' "ok"');
    // Stored headers show no value; X-Tenant goes, Accept comes.
    expect(screen.getByLabelText("Header 1 value")).toHaveValue("");
    await user.click(screen.getAllByRole("button", { name: "Remove" })[1]!);
    await user.click(screen.getByRole("button", { name: "Add header" }));
    await user.type(screen.getByLabelText("Header 2 name"), "Accept");
    await user.type(screen.getByLabelText("Header 2 value"), "application/json");
    await user.click(screen.getByRole("button", { name: "Save" }));

    await screen.findByRole("heading", { name: "payments" });
    expect(bodyOf(fetchFn, "PUT")).toEqual({
      name: "payments",
      url: "https://payments.example.com",
      interval_seconds: 120,
      timeout_ms: 8000,
      enabled: true,
      alerts_enabled: false,
      failure_threshold: 5,
      recovery_threshold: 2,
      tls_expiry_days: 7,
      expected_status_codes: [200, 204],
      body_contains: ' "ok"',
      method: "GET",
      headers: [{ name: "Authorization" }, { name: "Accept", value: "application/json" }],
      tags: [],
      status_group: null,
      reminder_minutes: 0,
      slo_target: null,
      public: false,
      public_name: null,
    });
  });

  it("pauses a monitor without changing its other settings", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    let current = existing;
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/monitors/m1": (_url, init) => {
        if (init?.method === "PUT") current = { ...current, ...JSON.parse(String(init.body)) };
        return { status: 200, body: current };
      },
      "/api/v1/monitors/m1/results": empty,
      "/api/v1/monitors/m1/incidents": empty,
    });
    renderApp(<App />, fetchFn, "/monitors/m1");

    await user.click(await screen.findByRole("button", { name: "Pause" }));

    expect(await screen.findByRole("button", { name: "Resume" })).toBeInTheDocument();
    expect(bodyOf(fetchFn, "PUT")).toMatchObject({ enabled: false, alerts_enabled: false, failure_threshold: 5 });
  });

  it("deletes a monitor only after confirmation", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const confirm = vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValueOnce(true);
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/monitors/m1": (_url, init) => (init?.method === "DELETE" ? { status: 204, body: null } : { status: 200, body: existing }),
      "/api/v1/monitors/m1/results": empty,
      "/api/v1/monitors/m1/incidents": empty,
      "/api/v1/monitors": [],
      "/api/v1/incidents": empty,
    });
    renderApp(<App />, fetchFn, "/monitors/m1");

    const remove = await screen.findByRole("button", { name: "Delete" });
    await user.click(remove);
    expect(fetchFn.calls.some((c) => c.init?.method === "DELETE")).toBe(false);

    await user.click(remove);
    expect(await screen.findByText("No monitors yet.")).toBeInTheDocument();
    expect(confirm).toHaveBeenLastCalledWith(expect.stringContaining("cannot be undone"));
  });
});

describe("validateMonitor byte limits", () => {
  it("counts the name in UTF-8 bytes, like the API", () => {
    const url = "https://example.com";
    expect(validateMonitor({ ...DEFAULTS, name: "ж".repeat(60), url }).name).toBeUndefined();
    expect(validateMonitor({ ...DEFAULTS, name: "ж".repeat(61), url }).name).toBeDefined();
  });
});
