import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { NotificationChannel } from "../api/types";
import { App } from "../App";
import { fakeFetch, renderApp, VALID_KEY } from "../test-utils";
import { newSecret, parseRecipients, toChannelInput, validateChannel, type ChannelFields } from "./ChannelForm";

const channel: NotificationChannel = {
  id: "c1",
  name: "ops hook",
  type: "webhook",
  url: "https://hooks.example.com/ops",
  recipients: null,
  tags: [],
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
  const valid: ChannelFields = {
    type: "webhook",
    name: "ops",
    url: "https://hooks.example.com",
    secret: "s".repeat(16),
    recipients: "",
    tags: "",
    enabled: true,
  };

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

  it("checks Slack URLs and email recipients", () => {
    const slack = { ...valid, type: "slack" as const, secret: "" };
    expect(validateChannel({ ...slack, url: "https://hooks.slack.com/services/T/B/x" }, true)).toEqual({});
    expect(validateChannel({ ...slack, url: "https://hooks.example.com/services/x" }, true).url).toBeDefined();
    expect(validateChannel({ ...slack, url: "http://hooks.slack.com/services/x" }, true).url).toBeDefined();

    const email = { ...valid, type: "email" as const, url: "", secret: "" };
    expect(validateChannel({ ...email, recipients: "ops@example.com,\n dev@example.com" }, true)).toEqual({});
    expect(validateChannel({ ...email, recipients: " " }, true).recipients).toBeDefined();
    expect(validateChannel({ ...email, recipients: "ops@example" }, true).recipients).toBeDefined();
    expect(validateChannel({ ...email, recipients: "a@example.com A@example.com" }, true).recipients).toBeDefined();
    const eleven = Array.from({ length: 11 }, (_, i) => `u${i}@example.com`).join(",");
    expect(validateChannel({ ...email, recipients: eleven }, true).recipients).toBeDefined();
  });

  it("sends only the chosen type's fields", () => {
    expect(toChannelInput({ ...valid, type: "email", recipients: "a@example.com; b@example.com" })).toEqual({
      type: "email",
      name: "ops",
      enabled: true,
      recipients: ["a@example.com", "b@example.com"],
      tags: [],
    });
    expect(toChannelInput({ ...valid, type: "slack", url: " https://hooks.slack.com/services/x " })).toEqual({
      type: "slack",
      name: "ops",
      enabled: true,
      url: "https://hooks.slack.com/services/x",
      tags: [],
    });
    expect(parseRecipients("")).toEqual([]);
  });

  it("checks tags like the API", () => {
    expect(validateChannel({ ...valid, tags: "team:payments, env:prod" }, true)).toEqual({});
    expect(validateChannel({ ...valid, tags: "Team" }, true).tags).toBeDefined();
    expect(toChannelInput({ ...valid, tags: "team:payments, env:prod, team:payments" }).tags).toEqual(["env:prod", "team:payments"]);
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
      tags: [],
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
    expect(body).toEqual({ type: "webhook", name: "ops hook", url: "https://hooks.example.com/ops", enabled: false, tags: [] });
    expect(body).not.toHaveProperty("secret");
  });

  it("creates an email channel", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const mail = { ...channel, type: "email", url: null, recipients: ["ops@example.com"] };
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/notification-channels": (_url, init) =>
        init?.method === "POST" ? { status: 201, body: mail } : { status: 200, body: [mail] },
    });
    renderApp(<App />, fetchFn, "/channels/new");

    await user.type(await screen.findByLabelText("Name"), "mail");
    await user.selectOptions(screen.getByLabelText("Type"), "email");
    expect(screen.queryByLabelText("Signing secret")).not.toBeInTheDocument();
    await user.type(screen.getByLabelText("Recipients"), "ops@example.com, oncall@example.com");
    await user.click(screen.getByRole("button", { name: "Create channel" }));

    expect(await screen.findByText("ops@example.com")).toBeInTheDocument();
    expect(screen.getByText("Email")).toBeInTheDocument();
    expect(bodyOf(fetchFn, "POST", "/api/v1/notification-channels")).toEqual({
      type: "email",
      name: "mail",
      enabled: true,
      recipients: ["ops@example.com", "oncall@example.com"],
      tags: [],
    });
  });

  it("routes a channel by tags, suggesting tags in use", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    const user = userEvent.setup();
    const routed = { ...channel, tags: ["team:payments"] };
    const fetchFn = fakeFetch({
      ...admin,
      "/api/v1/monitor-tags": [
        { tag: "env:prod", monitors: 3 },
        { tag: "team:payments", monitors: 2 },
      ],
      "/api/v1/notification-channels/c1": (_url, init) => ({ status: 200, body: init?.method === "PUT" ? routed : channel }),
      "/api/v1/notification-channels": () => ({ status: 200, body: [routed] }),
    });
    renderApp(<App />, fetchFn, "/channels/c1/edit");

    const tags = await screen.findByLabelText("Route by tags");
    await user.type(tags, "team:paymnts");
    expect(await screen.findByText(/No monitor has team:paymnts yet/)).toBeInTheDocument();
    await user.clear(tags);
    await user.click(await screen.findByRole("button", { name: "team:payments" }));
    expect(tags).toHaveValue("team:payments");
    expect(screen.queryByText(/No monitor has/)).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save" }));

    expect(await screen.findByRole("link", { name: "team:payments" })).toHaveAttribute("href", "/?tag=team%3Apayments");
    expect(bodyOf(fetchFn, "PUT", "/api/v1/notification-channels/c1")?.tags).toEqual(["team:payments"]);
  });

  it("shows channels without tags as receiving all incidents", async () => {
    sessionStorage.setItem("observatory.apiKey", VALID_KEY);
    renderApp(<App />, fakeFetch({ ...admin, "/api/v1/notification-channels": [channel] }), "/channels");
    expect(await screen.findByText("All")).toBeInTheDocument();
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
