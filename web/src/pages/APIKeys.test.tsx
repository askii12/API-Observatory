import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { APIKey } from "../api/types";
import { App } from "../App";
import { fakeFetch, renderApp, VALID_KEY } from "../test-utils";
import { validKeyName } from "./APIKeys";

// VALID_KEY is obs_ABCDEFGH…: the dashboard signs in with key "ops".
const keys: APIKey[] = [
  {
    id: "k1",
    name: "ops",
    role: "admin",
    prefix: "ABCDEFGH",
    created_at: "2026-12-01T00:00:00Z",
    last_used_at: "2026-12-20T00:00:00Z",
  },
  { id: "k2", name: "ci", role: "viewer", prefix: "ZZZZZZZZ", created_at: "2026-12-02T00:00:00Z", last_used_at: null },
];

function routes(onDelete?: (id: string) => { status: number; body: unknown }) {
  return fakeFetch({
    "/api/v1/monitors": [],
    "/api/v1/api-keys": (_url: URL, init?: RequestInit) =>
      init?.method === "POST"
        ? {
            status: 201,
            body: { ...keys[1], id: "k3", name: "deploy", prefix: "QQQQQQQQ", key: "obs_QQQQQQQQRRRRRRRRSSSSSSSSTT" },
          }
        : { status: 200, body: keys },
    "/api/v1/api-keys/k1": () => onDelete?.("k1") ?? { status: 204, body: null },
    "/api/v1/api-keys/k2": () => onDelete?.("k2") ?? { status: 204, body: null },
  });
}

afterEach(() => vi.restoreAllMocks());

describe("validKeyName", () => {
  it("matches the API", () => {
    expect(validKeyName(" ci ")).toBe(true);
    expect(validKeyName("  ")).toBe(false);
    expect(validKeyName("x".repeat(121))).toBe(false);
    // 61 Cyrillic letters are 122 bytes.
    expect(validKeyName("ж".repeat(61))).toBe(false);
  });
});

describe("API keys page", () => {
  it("lists keys and marks the one the dashboard uses", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(<App />, routes(), "/keys");

    const rows = (await screen.findAllByRole("row")) as [HTMLElement, HTMLElement, HTMLElement];
    expect(rows).toHaveLength(3);
    expect(within(rows[1]).getByText("· this dashboard")).toBeInTheDocument();
    expect(within(rows[1]).getByText("obs_ABCDEFGH…")).toBeInTheDocument();
    expect(within(rows[2]).getByText("Never")).toBeInTheDocument();
    expect(within(rows[2]).queryByText("· this dashboard")).toBeNull();
    expect(screen.getByRole("link", { name: "Keys" })).toBeInTheDocument();
  });

  it("creates a key and shows it once", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const fetchFn = routes();
    renderApp(<App />, fetchFn, "/keys");

    await user.type(await screen.findByLabelText("Name"), " deploy ");
    await user.selectOptions(screen.getByLabelText("Role"), "admin");
    await user.click(screen.getByRole("button", { name: "Create key" }));

    expect(await screen.findByText("obs_QQQQQQQQRRRRRRRRSSSSSSSSTT")).toBeInTheDocument();
    const post = fetchFn.calls.find((c) => c.init?.method === "POST")!;
    expect(JSON.parse(String(post.init?.body))).toEqual({ name: "deploy", role: "admin" });

    await user.click(screen.getByRole("button", { name: "Done" }));
    expect(screen.queryByText("obs_QQQQQQQQRRRRRRRRSSSSSSSSTT")).toBeNull();
  });

  it("rejects an empty name without calling the API", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const fetchFn = routes();
    renderApp(<App />, fetchFn, "/keys");

    await user.click(await screen.findByRole("button", { name: "Create key" }));
    expect(await screen.findByText(/Required/)).toBeInTheDocument();
    expect(fetchFn.calls.some((c) => c.init?.method === "POST")).toBe(false);
  });

  it("revokes another key, and signs out after revoking its own", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    vi.spyOn(window, "confirm").mockReturnValue(true);
    const user = userEvent.setup();
    const fetchFn = routes();
    renderApp(<App />, fetchFn, "/keys");

    const buttons = await screen.findAllByRole("button", { name: "Revoke" });
    await user.click(buttons[1]!);
    await waitFor(() =>
      expect(fetchFn.calls.some((c) => c.init?.method === "DELETE" && c.url.pathname === "/api/v1/api-keys/k2")).toBe(
        true,
      ),
    );
    expect(sessionStorage.getItem("observatory.apiKey")).toBe(VALID_KEY);

    await user.click(screen.getAllByRole("button", { name: "Revoke" })[0]!);
    await waitFor(() => expect(sessionStorage.getItem("observatory.apiKey")).toBeNull());
  });

  it("shows why the last admin key cannot be revoked", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    vi.spyOn(window, "confirm").mockReturnValue(true);
    const user = userEvent.setup();
    renderApp(<App />, routes(() => ({ status: 409, body: { error: "cannot delete the last admin key" } })), "/keys");

    await user.click((await screen.findAllByRole("button", { name: "Revoke" }))[0]!);
    expect(await screen.findByRole("alert")).toHaveTextContent("cannot delete the last admin key");
    expect(sessionStorage.getItem("observatory.apiKey")).toBe(VALID_KEY);
  });
});
