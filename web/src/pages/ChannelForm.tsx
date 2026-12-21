import { useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { ApiError } from "../api/client";
import type { ChannelInput, ChannelType } from "../api/types";
import { useAuth } from "../auth";
import { ErrorNotice } from "../components/ErrorNotice";
import { byteLength } from "../format";
import { useApi } from "../useApi";
import { isHttpUrl, parseTags, tagsError } from "./MonitorForm";

// Limits of the API, in UTF-8 bytes like its checks.
export const SECRET_BYTES = [16, 256] as const;
export const MAX_RECIPIENTS = 10;

export const CHANNEL_TYPES: { value: ChannelType; label: string }[] = [
  { value: "webhook", label: "Webhook" },
  { value: "slack", label: "Slack" },
  { value: "email", label: "Email" },
];

// ChannelFields is the form's state: the fields of every type, of which only
// the chosen type's are sent. recipients is the text as typed.
export interface ChannelFields {
  type: ChannelType;
  name: string;
  url: string;
  secret: string;
  recipients: string;
  // tags is the text as typed (ADR-0024).
  tags: string;
  enabled: boolean;
}

export type ChannelErrors = Partial<Record<keyof ChannelFields, string>>;

// parseRecipients splits on commas, semicolons and whitespace.
export function parseRecipients(text: string): string[] {
  return text.split(/[\s,;]+/).filter((r) => r !== "");
}

// A bare address with a dotted domain. The API's own check is stricter and
// has the last word.
const EMAIL = /^[^\s@<>",]+@[^\s@<>",]+\.[^\s@<>",]+$/;

// isSlackWebhookUrl mirrors the API: https://hooks.slack.com/services/...
export function isSlackWebhookUrl(value: string): boolean {
  try {
    const url = new URL(value.trim());
    return (
      url.protocol === "https:" &&
      url.hostname === "hooks.slack.com" &&
      url.pathname.startsWith("/services/") &&
      url.pathname.length > "/services/".length &&
      url.username === "" &&
      url.hash === ""
    );
  } catch {
    return false;
  }
}

// validateChannel applies the API's rules for the chosen type. creating says
// whether a webhook secret is required; on edit an empty one keeps the
// current secret.
export function validateChannel(input: ChannelFields, creating: boolean): ChannelErrors {
  const errors: ChannelErrors = {};
  const name = input.name.trim();
  if (name === "" || byteLength(name) > 120) errors.name = "Required, at most 120 bytes.";
  const tagError = tagsError(parseTags(input.tags));
  if (tagError) errors.tags = tagError;

  switch (input.type) {
    case "webhook":
      if (!isHttpUrl(input.url)) errors.url = "An absolute http:// or https:// URL.";
      if (input.secret === "") {
        if (creating) errors.secret = "Required: the receiver checks signatures with it.";
      } else if (byteLength(input.secret) < SECRET_BYTES[0] || byteLength(input.secret) > SECRET_BYTES[1]) {
        errors.secret = "From 16 to 256 bytes.";
      }
      break;
    case "slack":
      if (!isSlackWebhookUrl(input.url)) errors.url = "A Slack incoming webhook URL: https://hooks.slack.com/services/…";
      break;
    case "email": {
      const recipients = parseRecipients(input.recipients);
      const unique = new Set(recipients.map((r) => r.toLowerCase()));
      if (recipients.length === 0 || recipients.length > MAX_RECIPIENTS) {
        errors.recipients = `From 1 to ${MAX_RECIPIENTS} addresses.`;
      } else if (recipients.some((r) => r.length > 254 || !EMAIL.test(r))) {
        errors.recipients = "Bare addresses such as ops@example.com, separated by commas.";
      } else if (unique.size !== recipients.length) {
        errors.recipients = "An address is listed twice.";
      }
      break;
    }
  }
  return errors;
}

// toChannelInput builds the request body with only the chosen type's fields.
export function toChannelInput(input: ChannelFields): ChannelInput {
  const body: ChannelInput = { type: input.type, name: input.name.trim(), enabled: input.enabled, tags: parseTags(input.tags) };
  switch (input.type) {
    case "webhook":
      body.url = input.url.trim();
      // An omitted secret keeps the current one.
      if (input.secret) body.secret = input.secret;
      break;
    case "slack":
      body.url = input.url.trim();
      break;
    case "email":
      body.recipients = parseRecipients(input.recipients);
      break;
  }
  return body;
}

// newSecret returns 32 random bytes as hex: 64 characters, 256 bits.
export function newSecret(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(32));
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

// Route /channels/new creates a channel, /channels/:id/edit changes one.
export function ChannelFormPage() {
  const { id } = useParams();
  const existing = useApi((client, signal) => (id ? client.getChannel(id, signal) : Promise.resolve(undefined)), [id], 0);

  if (id && !existing.data) {
    return (
      <section>
        <ErrorNotice error={existing.error} />
        {!existing.error && <p className="muted">Loading…</p>}
      </section>
    );
  }
  const initial: ChannelFields = existing.data
    ? {
        type: existing.data.type,
        name: existing.data.name,
        url: existing.data.url ?? "",
        secret: "",
        recipients: (existing.data.recipients ?? []).join(", "),
        tags: existing.data.tags.join(", "),
        enabled: existing.data.enabled,
      }
    : { type: "webhook", name: "", url: "", secret: "", recipients: "", tags: "", enabled: true };
  return <ChannelForm key={id ?? "new"} id={id} initial={initial} />;
}

function ChannelForm({ id, initial }: { id: string | undefined; initial: ChannelFields }) {
  const { client, signOut } = useAuth();
  const navigate = useNavigate();
  const [input, setInput] = useState(initial);
  const [errors, setErrors] = useState<ChannelErrors>({});
  const [failure, setFailure] = useState<ApiError>();
  const [busy, setBusy] = useState(false);
  const creating = id === undefined;
  // Tags in use, to suggest and to flag tags no monitor has (ADR-0024).
  // Optional: the form works without them.
  const known = useApi((client, signal) => client.listMonitorTags(signal), [], 0);
  const typed = parseTags(input.tags);
  const inUse = new Set((known.data ?? []).map((t) => t.tag));
  const suggestions = [...inUse].filter((tag) => !typed.includes(tag));
  const unknown = known.data ? typed.filter((tag) => !inUse.has(tag)) : [];

  const set = <K extends keyof ChannelFields>(key: K, value: ChannelFields[K]) =>
    setInput((previous) => ({ ...previous, [key]: value }));

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const found = validateChannel(input, creating);
    setErrors(found);
    if (Object.keys(found).length > 0 || !client) return;

    setBusy(true);
    setFailure(undefined);
    try {
      if (id) await client.updateChannel(id, toChannelInput(input));
      else await client.createChannel(toChannelInput(input));
      navigate("/channels");
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) signOut();
      else if (error instanceof ApiError) setFailure(error);
      else throw error;
    } finally {
      setBusy(false);
    }
  };

  const describedBy = (key: keyof ChannelFields) => (errors[key] ? `${key}-error` : undefined);
  const error = (key: keyof ChannelFields) =>
    errors[key] && (
      <p className="error field-error" id={`${key}-error`}>
        {errors[key]}
      </p>
    );

  return (
    <section>
      <p>
        <Link to="/channels">← Channels</Link>
      </p>
      <h2>{creating ? "New channel" : `Edit ${initial.name}`}</h2>
      <form className="form" onSubmit={submit} noValidate>
        <div className="field">
          <label htmlFor="name">Name</label>
          <input
            id="name"
            value={input.name}
            aria-invalid={errors.name ? true : undefined}
            aria-describedby={describedBy("name")}
            onChange={(event) => set("name", event.target.value)}
          />
          {error("name")}
        </div>
        <div className="field">
          <label htmlFor="type">Type</label>
          <select
            id="type"
            value={input.type}
            disabled={!creating}
            onChange={(event) => {
              set("type", event.target.value as ChannelType);
              setErrors({});
            }}
          >
            {CHANNEL_TYPES.map((t) => (
              <option key={t.value} value={t.value}>
                {t.label}
              </option>
            ))}
          </select>
          {!creating && <p className="hint">The type cannot change: create a new channel instead.</p>}
        </div>

        {input.type === "webhook" && (
          <>
            <div className="field">
              <label htmlFor="url">Webhook URL</label>
              <input
                id="url"
                type="url"
                value={input.url}
                placeholder="https://hooks.example.com/observatory"
                aria-invalid={errors.url ? true : undefined}
                aria-describedby={describedBy("url")}
                onChange={(event) => set("url", event.target.value)}
              />
              {error("url") ?? <p className="hint">Only public addresses receive deliveries.</p>}
            </div>
            <div className="field">
              <label htmlFor="secret">Signing secret</label>
              <div className="row">
                <input
                  id="secret"
                  className="grow mono"
                  autoComplete="off"
                  spellCheck={false}
                  value={input.secret}
                  placeholder={creating ? "At least 16 characters" : "Leave empty to keep the current secret"}
                  aria-invalid={errors.secret ? true : undefined}
                  aria-describedby={describedBy("secret")}
                  onChange={(event) => set("secret", event.target.value)}
                />
                <button type="button" onClick={() => set("secret", newSecret())}>
                  Generate
                </button>
              </div>
              {error("secret") ?? (
                <p className="hint">
                  Signs each request (HMAC-SHA256, header <code>X-Observatory-Signature</code>). Copy it to the
                  receiver now: it is never shown again.
                </p>
              )}
            </div>
          </>
        )}

        {input.type === "slack" && (
          <div className="field">
            <label htmlFor="url">Slack webhook URL</label>
            <input
              id="url"
              type="url"
              value={input.url}
              placeholder="https://hooks.slack.com/services/…"
              aria-invalid={errors.url ? true : undefined}
              aria-describedby={describedBy("url")}
              onChange={(event) => set("url", event.target.value)}
            />
            {error("url") ?? (
              <p className="hint">
                An incoming webhook of your Slack app; it posts to one Slack channel. It contains a token: keep it
                private.
              </p>
            )}
          </div>
        )}

        {input.type === "email" && (
          <div className="field">
            <label htmlFor="recipients">Recipients</label>
            <textarea
              id="recipients"
              rows={3}
              value={input.recipients}
              placeholder="ops@example.com, oncall@example.com"
              aria-invalid={errors.recipients ? true : undefined}
              aria-describedby={describedBy("recipients")}
              onChange={(event) => set("recipients", event.target.value)}
            />
            {error("recipients") ?? (
              <p className="hint">
                Up to {MAX_RECIPIENTS} addresses, separated by commas. Sent through the SMTP server configured on the
                server (<code>SMTP_*</code>).
              </p>
            )}
          </div>
        )}

        <div className="field">
          <label htmlFor="tags">Route by tags</label>
          <input
            id="tags"
            value={input.tags}
            placeholder="team:payments"
            spellCheck={false}
            aria-invalid={errors.tags ? true : undefined}
            aria-describedby={describedBy("tags")}
            onChange={(event) => set("tags", event.target.value)}
          />
          {error("tags") ?? (
            <p className="hint">
              Empty: every incident. Otherwise only incidents of monitors with any of these tags, separated by commas.
            </p>
          )}
          {unknown.length > 0 && (
            <p className="hint warn-text">No monitor has {unknown.join(", ")} yet: nothing is routed by it.</p>
          )}
          {suggestions.length > 0 && (
            <p className="tag-suggestions">
              <span className="muted">In use:</span>
              {suggestions.map((tag) => (
                <button
                  key={tag}
                  type="button"
                  className="tag"
                  onClick={() => set("tags", [...typed, tag].join(", "))}
                >
                  {tag}
                </button>
              ))}
            </p>
          )}
        </div>

        <label className="check">
          <input type="checkbox" checked={input.enabled} onChange={(event) => set("enabled", event.target.checked)} />
          Enabled: receive incident notifications
        </label>
        <ErrorNotice error={failure} />
        <div className="actions">
          <button type="submit" disabled={busy}>
            {busy ? "Saving…" : creating ? "Create channel" : "Save"}
          </button>
          <Link to="/channels">Cancel</Link>
        </div>
      </form>
    </section>
  );
}
