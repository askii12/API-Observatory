import { useState, type FormEvent } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { ApiError } from "../api/client";
import type { MaintenanceInput, Monitor } from "../api/types";
import { useAuth } from "../auth";
import { ErrorNotice } from "../components/ErrorNotice";
import { useApi } from "../useApi";

// Limits of the API (ADR-0016).
export const MAX_TITLE_CHARS = 100;
export const MAX_DURATION_MS = 7 * 24 * 3600_000;

// MaintenanceFields is the form's state. Times are datetime-local values,
// in the browser's time zone; they are sent as UTC.
export interface MaintenanceFields {
  title: string;
  startsAt: string;
  endsAt: string;
  monitorIds: string[];
}

export type MaintenanceErrors = Partial<Record<keyof MaintenanceFields, string>>;

// toLocalInput formats an instant for a datetime-local input, to the minute.
export function toLocalInput(value: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return (
    `${value.getFullYear()}-${pad(value.getMonth() + 1)}-${pad(value.getDate())}` +
    `T${pad(value.getHours())}:${pad(value.getMinutes())}`
  );
}

// parseLocalInput reads a datetime-local value as local time; undefined when
// empty or invalid.
function parseLocalInput(value: string): Date | undefined {
  if (value === "") return undefined;
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? undefined : date;
}

// validateMaintenance applies the API's rules at now. A window may already
// have started, but not ended.
export function validateMaintenance(input: MaintenanceFields, now: Date = new Date()): MaintenanceErrors {
  const errors: MaintenanceErrors = {};
  const title = input.title.trim();
  if (title === "" || [...title].length > MAX_TITLE_CHARS) errors.title = `Required, at most ${MAX_TITLE_CHARS} characters.`;

  const starts = parseLocalInput(input.startsAt);
  const ends = parseLocalInput(input.endsAt);
  if (!starts) errors.startsAt = "Required.";
  if (!ends) errors.endsAt = "Required.";
  if (starts && ends) {
    if (ends <= starts) errors.endsAt = "After the start.";
    else if (ends.getTime() - starts.getTime() > MAX_DURATION_MS) errors.endsAt = "At most 7 days after the start.";
    else if (ends < now) errors.endsAt = "Not in the past.";
  }
  if (input.monitorIds.length === 0) errors.monitorIds = "Choose at least one monitor.";
  return errors;
}

export function toMaintenanceInput(input: MaintenanceFields): MaintenanceInput {
  return {
    title: input.title.trim(),
    starts_at: new Date(input.startsAt).toISOString(),
    ends_at: new Date(input.endsAt).toISOString(),
    monitor_ids: input.monitorIds,
  };
}

// Route /maintenance/new creates a window, /maintenance/:id/edit changes one.
export function MaintenanceFormPage() {
  const { id } = useParams();
  const existing = useApi((client, signal) => (id ? client.getMaintenance(id, signal) : Promise.resolve(undefined)), [id], 0);
  const monitors = useApi((client, signal) => client.listMonitors(signal), [], 0);

  if ((id && !existing.data) || !monitors.data) {
    return (
      <section>
        <ErrorNotice error={existing.error ?? monitors.error} />
        {!existing.error && !monitors.error && <p className="muted">Loading…</p>}
      </section>
    );
  }

  const now = new Date();
  const initial: MaintenanceFields = existing.data
    ? {
        title: existing.data.title,
        startsAt: toLocalInput(new Date(existing.data.starts_at)),
        endsAt: toLocalInput(new Date(existing.data.ends_at)),
        monitorIds: existing.data.monitor_ids,
      }
    : {
        title: "",
        startsAt: toLocalInput(new Date(now.getTime() + 3600_000)),
        endsAt: toLocalInput(new Date(now.getTime() + 2 * 3600_000)),
        monitorIds: [],
      };
  return <MaintenanceForm key={id ?? "new"} id={id} initial={initial} monitors={monitors.data} />;
}

function MaintenanceForm({ id, initial, monitors }: { id: string | undefined; initial: MaintenanceFields; monitors: Monitor[] }) {
  const { client, signOut } = useAuth();
  const navigate = useNavigate();
  const [input, setInput] = useState(initial);
  const [errors, setErrors] = useState<MaintenanceErrors>({});
  const [failure, setFailure] = useState<ApiError>();
  const [busy, setBusy] = useState(false);
  const creating = id === undefined;
  const sorted = [...monitors].sort((a, b) => a.name.localeCompare(b.name));

  const set = <K extends keyof MaintenanceFields>(key: K, value: MaintenanceFields[K]) =>
    setInput((previous) => ({ ...previous, [key]: value }));

  const toggle = (monitorId: string, checked: boolean) =>
    set("monitorIds", checked ? [...input.monitorIds, monitorId] : input.monitorIds.filter((m) => m !== monitorId));

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    const found = validateMaintenance(input);
    setErrors(found);
    if (Object.keys(found).length > 0 || !client) return;

    setBusy(true);
    setFailure(undefined);
    try {
      if (id) await client.updateMaintenance(id, toMaintenanceInput(input));
      else await client.createMaintenance(toMaintenanceInput(input));
      navigate("/maintenance");
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) signOut();
      else if (error instanceof ApiError) setFailure(error);
      else throw error;
    } finally {
      setBusy(false);
    }
  };

  const describedBy = (key: keyof MaintenanceFields) => (errors[key] ? `${key}-error` : undefined);
  const error = (key: keyof MaintenanceFields) =>
    errors[key] && (
      <p className="error field-error" id={`${key}-error`}>
        {errors[key]}
      </p>
    );

  return (
    <section>
      <p>
        <Link to="/maintenance">← Maintenance</Link>
      </p>
      <h2>{creating ? "New maintenance window" : `Edit ${initial.title}`}</h2>
      <form className="form" onSubmit={submit} noValidate>
        <div className="field">
          <label htmlFor="title">Title</label>
          <input
            id="title"
            value={input.title}
            placeholder="Database upgrade"
            aria-invalid={errors.title ? true : undefined}
            aria-describedby={describedBy("title")}
            onChange={(event) => set("title", event.target.value)}
          />
          {error("title") ?? (
            <p className="hint">Public: shown on the status page when the window covers a public monitor.</p>
          )}
        </div>
        <div className="field">
          <label htmlFor="startsAt">Starts</label>
          <div className="row">
            <input
              id="startsAt"
              type="datetime-local"
              value={input.startsAt}
              aria-invalid={errors.startsAt ? true : undefined}
              aria-describedby={describedBy("startsAt")}
              onChange={(event) => set("startsAt", event.target.value)}
            />
            <button type="button" onClick={() => set("startsAt", toLocalInput(new Date()))}>
              Now
            </button>
          </div>
          {error("startsAt")}
        </div>
        <div className="field">
          <label htmlFor="endsAt">Ends</label>
          <input
            id="endsAt"
            type="datetime-local"
            value={input.endsAt}
            aria-invalid={errors.endsAt ? true : undefined}
            aria-describedby={describedBy("endsAt")}
            onChange={(event) => set("endsAt", event.target.value)}
          />
          {error("endsAt") ?? <p className="hint">In your time zone; at most 7 days long.</p>}
        </div>
        <fieldset className="field" aria-describedby={describedBy("monitorIds")}>
          <legend>Monitors</legend>
          {sorted.length === 0 && <p className="muted">No monitors yet.</p>}
          {sorted.map((monitor) => (
            <label className="check" key={monitor.id}>
              <input
                type="checkbox"
                checked={input.monitorIds.includes(monitor.id)}
                onChange={(event) => toggle(monitor.id, event.target.checked)}
              />
              {monitor.name}
            </label>
          ))}
          {error("monitorIds")}
        </fieldset>
        <p className="hint">
          While the window is active, no incident opens for these monitors and their checks count neither for nor
          against availability and the SLO. Checks already made are not changed.
        </p>
        <ErrorNotice error={failure} />
        <div className="actions">
          <button type="submit" disabled={busy}>
            {busy ? "Saving…" : creating ? "Create window" : "Save"}
          </button>
          <Link to="/maintenance">Cancel</Link>
        </div>
      </form>
    </section>
  );
}
