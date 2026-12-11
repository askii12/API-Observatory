import { useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { ApiError } from "../api/client";
import type { ChannelInput } from "../api/types";
import { useAuth } from "../auth";
import { ErrorNotice } from "../components/ErrorNotice";
import { byteLength } from "../format";
import { useApi } from "../useApi";
import { isHttpUrl } from "./MonitorForm";

// Limits of the API, in UTF-8 bytes like its checks.
export const SECRET_BYTES = [16, 256] as const;

export type ChannelErrors = Partial<Record<keyof ChannelInput, string>>;

// validateChannel applies the API's rules. creating says whether a secret is
// required; on edit an empty secret keeps the current one.
export function validateChannel(input: ChannelInput, creating: boolean): ChannelErrors {
  const errors: ChannelErrors = {};
  const name = input.name.trim();
  if (name === "" || byteLength(name) > 120) errors.name = "Required, at most 120 bytes.";
  if (!isHttpUrl(input.url)) errors.url = "An absolute http:// or https:// URL.";

  const secret = input.secret ?? "";
  if (secret === "") {
    if (creating) errors.secret = "Required: the receiver checks signatures with it.";
  } else if (byteLength(secret) < SECRET_BYTES[0] || byteLength(secret) > SECRET_BYTES[1]) {
    errors.secret = "From 16 to 256 bytes.";
  }
  return errors;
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
  const initial: ChannelInput = existing.data
    ? { name: existing.data.name, url: existing.data.url, enabled: existing.data.enabled, secret: "" }
    : { name: "", url: "", enabled: true, secret: "" };
  return <ChannelForm key={id ?? "new"} id={id} initial={initial} />;
}

function ChannelForm({ id, initial }: { id: string | undefined; initial: ChannelInput }) {
  const { client, signOut } = useAuth();
  const navigate = useNavigate();
  const [input, setInput] = useState(initial);
  const [errors, setErrors] = useState<ChannelErrors>({});
  const [failure, setFailure] = useState<ApiError>();
  const [busy, setBusy] = useState(false);
  const creating = id === undefined;

  const set = <K extends keyof ChannelInput>(key: K, value: ChannelInput[K]) =>
    setInput((previous) => ({ ...previous, [key]: value }));

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const found = validateChannel(input, creating);
    setErrors(found);
    if (Object.keys(found).length > 0 || !client) return;

    const body: ChannelInput = { name: input.name.trim(), url: input.url.trim(), enabled: input.enabled };
    // An omitted secret keeps the current one.
    if (input.secret) body.secret = input.secret;

    setBusy(true);
    setFailure(undefined);
    try {
      if (id) await client.updateChannel(id, body);
      else await client.createChannel(body);
      navigate("/channels");
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) signOut();
      else if (error instanceof ApiError) setFailure(error);
      else throw error;
    } finally {
      setBusy(false);
    }
  };

  const describedBy = (key: keyof ChannelInput) => (errors[key] ? `${key}-error` : undefined);
  const error = (key: keyof ChannelInput) =>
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
      <h2>{creating ? "New webhook channel" : `Edit ${initial.name}`}</h2>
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
              Signs each request (HMAC-SHA256, header <code>X-Observatory-Signature</code>). Copy it to the receiver
              now: it is never shown again.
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
