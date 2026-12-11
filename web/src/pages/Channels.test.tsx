import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { NotificationChannel } from "../api/types";
import { App } from "../App";
import { fakeFetch, renderApp, VALID_KEY } from "../test-utils";
import { newSecret, validateChannel } from "./ChannelForm";

const channel: NotificationChannel = {
  id: "c1",
  name: "ops hook",
  type: "webhook",
  url: "https://hooks.example.com/ops",
  enabled: true,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};
const admin = { "/api/v1/api-keys": [] };
const empty = { data: [], limit: 20, offset: 0 };

function bodyOf(fetchFn: ReturnType<typeof fakeFetch>, method: string, path: string) {
  const call = fetchFn.calls.find((c) => c.init?.method === method && c.url.pathname === path);
  return call ? (JSON.parse(String(call.init?.body ?? "null")) as Record<string, unknown>) : undefined;
}

afterEach(() => vi.restoreAllMocks());

describe("validateChannel", () => {
  const valid = { name: "ops", url: "https://hooks.example.com", enabled: true, secret: "s".repeat(16) };

  it("requires a secret on create only", () => {
    expect(validateChannel(valid, true)).toEqual({});
    expect(validateChannel({ ...valid, secret: "" }, true).secret).toBeDefined();
    expect(validateChannel({ ...valid, secret: "" }, false)).toEqual({});
  });

  it("counts lengths in UTF-8 bytes, like the API", () => {
    // 8 Cyrillic letters are 16 bytes: long enough for a secret.
    expect(validateChannel({ ...valid, secret: "жжжжжжжж" }, true).secret).toBeUndefined();
    expect(validateChannel({ ...valid, secret: "s".repeat(15) }, true).secret).toBeDefined();
    // 61 Cyrillic letters are 122 bytes: too long for a name.
    expect(validateChannel({ ...valid, name: "ж".repeat(61) }, true).name).toBeDefined();
    expect(validateChannel({ ...valid, url: "hooks.example.com" }, true).url).toBeDefined();
  });

  it("generates 256-bit hex secrets", () => {
    const secret = newSecret();
    expect(secret).toMatch(/^[0-9a-f]{64}$/);
    expect(newSecret()).not.toBe(secret);
  });
});

describe("channels", () => {
  it("shows the Channels link to admins only", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(<App />, fakeFetch({ ...admin, "/api/v1/monitors": [], "/api/v1/incidents": empty }));
    expect(await screen.findByRole("link", { name: "Channels" })).toBeInTheDocument();
  });

  it("hides the Channels link from viewers", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const fetchFn = fakeFetch({
      "/api/v1/api-keys": () => ({ status: 403, body: { error: "insufficient role" } }),
      "/api/v1/monitors": [],
      "/api/v1/incidents": empty,
    });
    renderApp(<App />, fetchFn);
    await waitFor(() => expect(fetchFn.calls.some((c) => c.url.pathname === "/api/v1/api-keys")).toBe(true));
    await screen.findByText("No monitors yet.");
    expect(screen.queryByRole("link", { name: "Channels" })).not.toBeInTheDocument();
  });

  it("creates a webhook channel with a generated secret", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/notification-channels": (_url, init) =>
        init?.method === "POST" ? { status: 201, body: channel } : { status: 200, body: [channel] },
    });
    renderApp(<App />, fetchFn, "/channels/new");

    await user.type(await screen.findByLabelText("Name"), " ops hook ");
    await user.type(screen.getByLabelText("Webhook URL"), "https://hooks.example.com/ops");
    await user.click(screen.getByRole("button", { name: "Generate" }));
    const secret = (screen.getByLabelText("Signing secret") as HTMLInputElement).value;
    await user.click(screen.getByRole("button", { name: "Create channel" }));

    expect(await screen.findByRole("heading", { name: "Notification channels" })).toBeInTheDocument();
    expect(bodyOf(fetchFn, "POST", "/api/v1/notification-channels")).toEqual({
      type: "webhook",
      name: "ops hook",
      url: "https://hooks.example.com/ops",
      enabled: true,
      secret,
    });
  });

  it("keeps the secret when it is left empty on edit", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/notification-channels/c1": (_url, init) => ({
        status: 200,
        body: init?.method === "PUT" ? { ...channel, enabled: false } : channel,
      }),
      "/api/v1/notification-channels": [channel],
    });
    renderApp(<App />, fetchFn, "/channels/c1/edit");

    const enabled = await screen.findByRole("checkbox", { name: /Enabled/ });
    await user.click(enabled);
    await user.click(screen.getByRole("button", { name: "Save" }));

    await screen.findByRole("heading", { name: "Notification channels" });
    const body = bodyOf(fetchFn, "PUT", "/api/v1/notification-channels/c1");
    expect(body).toEqual({ type: "webhook", name: "ops hook", url: "https://hooks.example.com/ops", enabled: false });
    expect(body).not.toHaveProperty("secret");
  });

  it("reports test deliveries", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    let delivered = false;
    renderApp(
      <App />,
      fakeFetch({
        ...admin,
        "/api/v1/notification-channels": [channel],
        "/api/v1/notification-channels/c1/test": () => ({
          status: 200,
          body: delivered ? { delivered: true } : { delivered: false, status_code: 500 },
        }),
      }),
      "/channels",
    );

    await user.click(await screen.findByRole("button", { name: "Send test" }));
    expect(await screen.findByText("Not delivered: the receiver answered 500")).toBeInTheDocument();

    delivered = true;
    await user.click(screen.getByRole("button", { name: "Send test" }));
    expect(await screen.findByText("Delivered.")).toBeInTheDocument();
  });

  it("deletes a channel after confirmation", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    vi.spyOn(window, "confirm").mockReturnValue(true);
    let channels = [channel];
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/notification-channels": () => ({ status: 200, body: channels }),
      "/api/v1/notification-channels/c1": () => {
        channels = [];
        return { status: 204, body: null };
      },
    });
    renderApp(<App />, fetchFn, "/channels");

    await user.click(await screen.findByRole("button", { name: "Delete" }));
    expect(await screen.findByText("No channels yet.")).toBeInTheDocument();
    expect(fetchFn.calls.some((c) => c.init?.method === "DELETE")).toBe(true);
  });

  it("explains a 403 when a viewer opens the page", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(
      <App />,
      fakeFetch({ "/api/v1/notification-channels": () => ({ status: 403, body: { error: "insufficient role" } }) }),
      "/channels",
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("does not allow this");
  });
});
