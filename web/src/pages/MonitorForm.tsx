import { useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { ApiError } from "../api/client";
import { monitorInput, type HeaderInput, type MonitorInput, type RequestMethod } from "../api/types";
import { useAuth } from "../auth";
import { ErrorNotice } from "../components/ErrorNotice";
import { byteLength } from "../format";
import { useApi } from "../useApi";

// The same rules as the API (docs/api/openapi.yaml), no stricter: the API
// answers any invalid field with one generic message, so the form checks
// them itself to say which field is wrong.
export const LIMITS = {
  name: 120,
  interval: [30, 86400],
  timeout: [500, 30000],
  threshold: [1, 100],
  tlsExpiryDays: [0, 365],
  reminderMinutes: [15, 1440],
  statusCode: [100, 599],
  statusCodes: 10,
  bodyContains: 256,
  headers: 10,
  headerName: 64,
  headerValue: 1024,
  sloTarget: [50, 99.999],
  publicName: 100,
  tags: 10,
  tag: 32,
  statusGroup: 60,
} as const;

// isHttpUrl matches the API's check: an absolute http or https URL with a host.
export function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value.trim());
    return (url.protocol === "http:" || url.protocol === "https:") && url.hostname !== "";
  } catch {
    return false;
  }
}

export const DEFAULTS: MonitorInput = {
  name: "",
  url: "",
  interval_seconds: 60,
  timeout_ms: 5000,
  enabled: true,
  alerts_enabled: true,
  failure_threshold: 3,
  recovery_threshold: 1,
  tls_expiry_days: 14,
  reminder_minutes: 0,
  expected_status_codes: [],
  body_contains: null,
  method: "GET",
  headers: [],
  slo_target: null,
  public: false,
  public_name: null,
  tags: [],
  status_group: null,
};

export type FieldErrors = Partial<Record<keyof MonitorInput, string>>;

function inRange(value: number, [min, max]: readonly [number, number]): boolean {
  return Number.isInteger(value) && value >= min && value <= max;
}

// validSLOTarget matches the API (ADR-0008): 50 to 99.999 with at most three
// decimals, which the database stores exactly.
export function validSLOTarget(value: number): boolean {
  const [min, max] = LIMITS.sloTarget;
  if (!Number.isFinite(value) || value < min || value > max) return false;
  const scaled = value * 1000;
  return Math.abs(scaled - Math.round(scaled)) < 1e-6;
}

// parseStatusCodes reads "200, 204" (commas or spaces) as codes; anything
// that is not a number becomes NaN, which validation rejects.
export function parseStatusCodes(text: string): number[] {
  return text
    .split(/[\s,]+/)
    .filter((part) => part !== "")
    .map(Number);
}

// parseTags reads the tags field: separated by commas or spaces, without
// duplicates, sorted as the API returns them.
export function parseTags(text: string): string[] {
  return [...new Set(text.split(/[\s,]+/).filter((part) => part !== ""))].sort();
}

// The API's tag rule (ADR-0022).
const TAG = /^[a-z0-9][a-z0-9._:\/-]*$/;

// tagsError checks tags against the API's rules; undefined when they pass.
export function tagsError(tags: string[]): string | undefined {
  const bad = tags.find((tag) => !TAG.test(tag) || tag.length > LIMITS.tag);
  if (bad !== undefined) return `"${bad}": lower-case letters, digits and - _ . : /, at most ${LIMITS.tag} characters.`;
  if (tags.length > LIMITS.tags) return `At most ${LIMITS.tags} tags.`;
  return undefined;
}

// parseSLOTarget reads the form field: empty means no SLO, anything that is
// not a number is NaN, which validation rejects.
export function parseSLOTarget(text: string): number | null {
  const trimmed = text.trim();
  return trimmed === "" ? null : Number(trimmed);
}

// Header names the API refuses: the probe or the transport sets them (ADR-0021).
const RESERVED_HEADERS = new Set([
  "host",
  "content-length",
  "transfer-encoding",
  "connection",
  "keep-alive",
  "upgrade",
  "te",
  "trailer",
  "proxy-authorization",
  "proxy-connection",
  "accept-encoding",
]);

// HeaderRow is one header in the form. A stored header (original set) has
// an empty value until replaced: the API never returns values.
export interface HeaderRow {
  name: string;
  value: string;
  original?: string;
}

export function headerRows(headers: HeaderInput[]): HeaderRow[] {
  return headers.map(({ name }) => ({ name, value: "", original: name }));
}

// keepsStoredValue: a stored header, not renamed, left empty.
function keepsStoredValue(row: HeaderRow): boolean {
  return row.value === "" && row.original !== undefined && row.original.toLowerCase() === row.name.trim().toLowerCase();
}

// headerInputs turns rows into the request field; blank new rows are dropped.
export function headerInputs(rows: HeaderRow[]): HeaderInput[] {
  return rows
    .filter((row) => row.name.trim() !== "" || row.value !== "" || row.original !== undefined)
    .map((row) => (keepsStoredValue(row) ? { name: row.name.trim() } : { name: row.name.trim(), value: row.value }));
}

const TOKEN = /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/;
const VALUE = /^[!-~]([ -~]*[!-~])?$/;

// validateHeaders mirrors the API; it returns a message or undefined.
export function validateHeaders(headers: HeaderInput[]): string | undefined {
  if (headers.length > LIMITS.headers) return `At most ${LIMITS.headers} headers.`;
  const seen = new Set<string>();
  for (const { name, value } of headers) {
    const key = name.toLowerCase();
    if (!TOKEN.test(name) || name.length > LIMITS.headerName) return `"${name}" is not a valid header name.`;
    if (RESERVED_HEADERS.has(key)) return `${name} is set by the probe and cannot be changed.`;
    if (seen.has(key)) return `${name} is listed twice.`;
    seen.add(key);
    if (value !== undefined && (!VALUE.test(value) || value.length > LIMITS.headerValue)) {
      return `The value of ${name} must be 1 to ${LIMITS.headerValue} visible ASCII characters, no space at either end.`;
    }
  }
  return undefined;
}

export function validateMonitor(input: MonitorInput): FieldErrors {
  const errors: FieldErrors = {};
  const name = input.name.trim();
  if (name === "" || byteLength(name) > LIMITS.name) {
    errors.name = `Required, at most ${LIMITS.name} bytes (fewer characters outside Latin script).`;
  }

  if (!isHttpUrl(input.url)) errors.url = "An absolute http:// or https:// URL.";

  if (!inRange(input.interval_seconds, LIMITS.interval)) errors.interval_seconds = "From 30 to 86400 seconds.";
  if (!inRange(input.timeout_ms, LIMITS.timeout)) errors.timeout_ms = "From 500 to 30000 ms.";
  if (!inRange(input.failure_threshold, LIMITS.threshold)) errors.failure_threshold = "From 1 to 100.";
  if (!inRange(input.recovery_threshold, LIMITS.threshold)) errors.recovery_threshold = "From 1 to 100.";
  if (!inRange(input.tls_expiry_days, LIMITS.tlsExpiryDays)) errors.tls_expiry_days = "From 0 to 365 days; 0 turns it off.";
  if (input.reminder_minutes !== 0 && !inRange(input.reminder_minutes, LIMITS.reminderMinutes)) {
    errors.reminder_minutes = "0, or from 15 to 1440 minutes.";
  }
  if (
    !input.expected_status_codes.every((code) => inRange(code, LIMITS.statusCode)) ||
    new Set(input.expected_status_codes).size > LIMITS.statusCodes
  ) {
    errors.expected_status_codes = `Up to ${LIMITS.statusCodes} codes from 100 to 599; empty for any 2xx or 3xx.`;
  }
  if (input.body_contains !== null && [...input.body_contains].length > LIMITS.bodyContains) {
    errors.body_contains = `At most ${LIMITS.bodyContains} characters.`;
  }
  if (input.method === "HEAD" && input.body_contains !== null) {
    errors.method = "A HEAD response has no body: use GET to check the body.";
  }
  const headerError = validateHeaders(input.headers);
  if (headerError) errors.headers = headerError;
  if (input.slo_target !== null && !validSLOTarget(input.slo_target)) {
    errors.slo_target = "From 50 to 99.999, at most three decimals; empty for no SLO.";
  }
  if (input.public_name !== null && [...input.public_name.trim()].length > LIMITS.publicName) {
    errors.public_name = `At most ${LIMITS.publicName} characters.`;
  }
  const tagError = tagsError(input.tags);
  if (tagError) errors.tags = tagError;
  if (input.status_group !== null && [...input.status_group.trim()].length > LIMITS.statusGroup) {
    errors.status_group = `At most ${LIMITS.statusGroup} characters.`;
  }
  return errors;
}

// Route /monitors/new creates a monitor, /monitors/:id/edit changes one.
export function MonitorFormPage() {
  const { id } = useParams();
  const existing = useApi((client, signal) => (id ? client.getMonitor(id, signal) : Promise.resolve(undefined)), [id], 0);

  if (id && !existing.data) {
    return (
      <section>
        <ErrorNotice error={existing.error} />
        {!existing.error && <p className="muted">Loading…</p>}
      </section>
    );
  }
  // Keyed, so the form starts from the loaded monitor.
  return <MonitorForm key={id ?? "new"} id={id} initial={existing.data ? monitorInput(existing.data) : DEFAULTS} />;
}

function MonitorForm({ id, initial }: { id: string | undefined; initial: MonitorInput }) {
  const { client, signOut } = useAuth();
  const navigate = useNavigate();
  const [input, setInput] = useState(initial);
  // Kept as text so a half-typed "99." is not lost; parsed on submit.
  const [sloText, setSloText] = useState(initial.slo_target === null ? "" : String(initial.slo_target));
  const [codesText, setCodesText] = useState(initial.expected_status_codes.join(", "));
  const [rows, setRows] = useState(() => headerRows(initial.headers));
  const [tagsText, setTagsText] = useState(initial.tags.join(", "));
  const [errors, setErrors] = useState<FieldErrors>({});
  const [failure, setFailure] = useState<ApiError>();
  const [busy, setBusy] = useState(false);

  const set = <K extends keyof MonitorInput>(key: K, value: MonitorInput[K]) =>
    setInput((previous) => ({ ...previous, [key]: value }));

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const withSLO = {
      ...input,
      slo_target: parseSLOTarget(sloText),
      expected_status_codes: [...new Set(parseStatusCodes(codesText))].sort((a, b) => a - b),
      // Empty means no body check; otherwise kept exactly, spaces included.
      body_contains: input.body_contains === "" ? null : input.body_contains,
      headers: headerInputs(rows),
      tags: parseTags(tagsText),
    };
    const found = validateMonitor(withSLO);
    setErrors(found);
    if (Object.keys(found).length > 0 || !client) return;

    setBusy(true);
    setFailure(undefined);
    // Blank means no public name, as in the API.
    const publicName = input.public_name?.trim() ? input.public_name.trim() : null;
    const body = { ...withSLO, name: input.name.trim(), url: input.url.trim(), public_name: publicName, status_group: input.status_group?.trim() ? input.status_group.trim() : null };
    try {
      const saved = id ? await client.updateMonitor(id, body) : await client.createMonitor(body);
      navigate(`/monitors/${saved.id}`);
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) signOut();
      else if (error instanceof ApiError) setFailure(error);
      else throw error;
    } finally {
      setBusy(false);
    }
  };

  const field = (key: keyof MonitorInput, label: string, control: React.ReactNode, hint?: string) => (
    <div className="field">
      <label htmlFor={key}>{label}</label>
      {control}
      {errors[key] ? (
        <p className="error field-error" id={`${key}-error`}>
          {errors[key]}
        </p>
      ) : (
        hint && <p className="hint">{hint}</p>
      )}
    </div>
  );

  const number = (
    key: "interval_seconds" | "timeout_ms" | "failure_threshold" | "recovery_threshold" | "tls_expiry_days" | "reminder_minutes",
  ) => (
    <input
      id={key}
      type="number"
      inputMode="numeric"
      value={Number.isNaN(input[key]) ? "" : input[key]}
      aria-invalid={errors[key] ? true : undefined}
      aria-describedby={errors[key] ? `${key}-error` : undefined}
      onChange={(event) => set(key, event.target.valueAsNumber)}
    />
  );

  return (
    <section>
      <p>
        <Link to={id ? `/monitors/${id}` : "/"}>← {id ? "Back to monitor" : "Monitors"}</Link>
      </p>
      <h2>{id ? `Edit ${initial.name}` : "New monitor"}</h2>
      <form className="form" onSubmit={submit} noValidate>
        {field(
          "name",
          "Name",
          <input
            id="name"
            value={input.name}
            aria-invalid={errors.name ? true : undefined}
            aria-describedby={errors.name ? "name-error" : undefined}
            onChange={(event) => set("name", event.target.value)}
          />,
        )}
        {field(
          "url",
          "URL",
          <input
            id="url"
            type="url"
            value={input.url}
            placeholder="https://example.com/health"
            aria-invalid={errors.url ? true : undefined}
            aria-describedby={errors.url ? "url-error" : undefined}
            onChange={(event) => set("url", event.target.value)}
          />,
          "Only public addresses are reachable; redirects are not followed.",
        )}
        {field(
          "tags",
          "Tags",
          <input
            id="tags"
            value={tagsText}
            placeholder="team:payments, env:prod"
            spellCheck={false}
            aria-invalid={errors.tags ? true : undefined}
            aria-describedby={errors.tags ? "tags-error" : undefined}
            onChange={(event) => setTagsText(event.target.value)}
          />,
          "Internal labels for filtering the list, separated by commas. Never shown on the status page.",
        )}
        <div className="row">
          {field("interval_seconds", "Interval (s)", number("interval_seconds"))}
          {field("timeout_ms", "Timeout (ms)", number("timeout_ms"))}
        </div>
        <div className="row">
          {field(
            "expected_status_codes",
            "Expected status codes",
            <input
              id="expected_status_codes"
              inputMode="numeric"
              value={codesText}
              placeholder="200, 204"
              aria-invalid={errors.expected_status_codes ? true : undefined}
              aria-describedby={errors.expected_status_codes ? "expected_status_codes-error" : undefined}
              onChange={(event) => setCodesText(event.target.value)}
            />,
            "Empty for any 2xx or 3xx. Redirects are not followed.",
          )}
          {field(
            "body_contains",
            "Response must contain",
            <input
              id="body_contains"
              value={input.body_contains ?? ""}
              placeholder='"status":"ok"'
              aria-invalid={errors.body_contains ? true : undefined}
              aria-describedby={errors.body_contains ? "body_contains-error" : undefined}
              onChange={(event) => set("body_contains", event.target.value)}
            />,
            "Exact, case-sensitive, in the first 64 KiB. Visible to viewers: no secrets.",
          )}
        </div>
        {field(
          "method",
          "Method",
          <select
            id="method"
            value={input.method}
            aria-invalid={errors.method ? true : undefined}
            aria-describedby={errors.method ? "method-error" : undefined}
            onChange={(event) => set("method", event.target.value as RequestMethod)}
          >
            <option value="GET">GET</option>
            <option value="HEAD">HEAD</option>
          </select>,
          "HEAD skips the body, so it cannot check what the response contains.",
        )}
        <fieldset className="headers" aria-describedby={errors.headers ? "headers-error" : "headers-hint"}>
          <legend>Request headers</legend>
          {rows.map((row, index) => (
            <div className="row header-row" key={index}>
              <input
                aria-label={`Header ${index + 1} name`}
                value={row.name}
                placeholder="Authorization"
                spellCheck={false}
                onChange={(event) =>
                  setRows(rows.map((r, i) => (i === index ? { ...r, name: event.target.value } : r)))
                }
              />
              <input
                aria-label={`Header ${index + 1} value`}
                type="password"
                autoComplete="off"
                value={row.value}
                placeholder={row.original !== undefined ? "Stored value kept" : "Value"}
                onChange={(event) =>
                  setRows(rows.map((r, i) => (i === index ? { ...r, value: event.target.value } : r)))
                }
              />
              <button type="button" onClick={() => setRows(rows.filter((_, i) => i !== index))}>
                Remove
              </button>
            </div>
          ))}
          <button
            type="button"
            disabled={rows.length >= LIMITS.headers}
            onClick={() => setRows([...rows, { name: "", value: "" }])}
          >
            Add header
          </button>
          {errors.headers ? (
            <p className="error field-error" id="headers-error">
              {errors.headers}
            </p>
          ) : (
            <p className="hint" id="headers-hint">
              Sent with every check. Values are never shown again; leave a stored value empty to keep it.
            </p>
          )}
        </fieldset>
        <label className="check">
          <input type="checkbox" checked={input.enabled} onChange={(event) => set("enabled", event.target.checked)} />
          Enabled: probe on schedule
        </label>
        <label className="check">
          <input
            type="checkbox"
            checked={input.alerts_enabled}
            onChange={(event) => set("alerts_enabled", event.target.checked)}
          />
          Alerts: open incidents and notify channels
        </label>
        <div className="row">
          {field("failure_threshold", "Failures to open an incident", number("failure_threshold"))}
          {field("recovery_threshold", "Successes to resolve it", number("recovery_threshold"))}
        </div>
        {field(
          "tls_expiry_days",
          "Warn before certificate expiry (days)",
          number("tls_expiry_days"),
          "Opens an incident when the TLS certificate expires within this many days. 0 turns it off.",
        )}
        {field(
          "reminder_minutes",
          "Remind every (minutes)",
          number("reminder_minutes"),
          "Repeats the notification of an open down incident until an admin acknowledges it. 0 turns it off.",
        )}
        {field(
          "slo_target",
          "SLO target (%)",
          <input
            id="slo_target"
            inputMode="decimal"
            value={sloText}
            placeholder="99.9"
            aria-invalid={errors.slo_target ? true : undefined}
            aria-describedby={errors.slo_target ? "slo_target-error" : undefined}
            onChange={(event) => setSloText(event.target.value)}
          />,
          "Share of checks that should succeed over 28 days. Empty for no SLO.",
        )}
        <label className="check">
          <input type="checkbox" checked={input.public} onChange={(event) => set("public", event.target.checked)} />
          Public: show on the status page (name and availability only)
        </label>
        {field(
          "public_name",
          "Public name",
          <input
            id="public_name"
            value={input.public_name ?? ""}
            placeholder={input.name.trim() || "Same as the name"}
            aria-invalid={errors.public_name ? true : undefined}
            aria-describedby={errors.public_name ? "public_name-error" : undefined}
            onChange={(event) => set("public_name", event.target.value)}
          />,
          "Shown on the status page instead of the name. Empty to use the name.",
        )}
        {field(
          "status_group",
          "Status page group",
          <input
            id="status_group"
            value={input.status_group ?? ""}
            placeholder="API"
            aria-invalid={errors.status_group ? true : undefined}
            aria-describedby={errors.status_group ? "status_group-error" : undefined}
            onChange={(event) => set("status_group", event.target.value)}
          />,
          "The heading this monitor appears under on the status page. Empty for none.",
        )}
        <ErrorNotice error={failure} />
        <div className="actions">
          <button type="submit" disabled={busy}>
            {busy ? "Saving…" : id ? "Save" : "Create monitor"}
          </button>
          <Link to={id ? `/monitors/${id}` : "/"}>Cancel</Link>
        </div>
      </form>
    </section>
  );
}
