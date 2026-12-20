import { useState } from "react";
import { Link } from "react-router";
import type { AuditEvent, AuditTargetType } from "../api/types";
import { ErrorNotice } from "../components/ErrorNotice";
import { formatDateTime } from "../format";
import { useApi } from "../useApi";

export const AUDIT_PAGE_SIZE = 50;

export const TARGET_TYPES: { value: AuditTargetType; label: string }[] = [
  { value: "monitor", label: "Monitor" },
  { value: "notification_channel", label: "Notification channel" },
  { value: "maintenance_window", label: "Maintenance window" },
  { value: "api_key", label: "API key" },
];

const VERBS: Record<string, string> = { create: "Created", update: "Updated", delete: "Deleted" };

// describeAction turns "notification_channel.update" into "Updated".
export function describeAction(action: string): string {
  const verb = action.slice(action.lastIndexOf(".") + 1);
  return VERBS[verb] ?? action;
}

// targetLink is where a target that still exists can be seen; API keys
// have no page.
function targetLink(event: AuditEvent): string | undefined {
  switch (event.target_type) {
    case "monitor":
      return `/monitors/${event.target_id}`;
    case "notification_channel":
      return `/channels/${event.target_id}/edit`;
    case "maintenance_window":
      return "/maintenance";
    default:
      return undefined;
  }
}

// Audit lists configuration changes (ADR-0020). It is admin only, as is
// the API behind it; viewers do not see it in the navigation.
export function Audit() {
  const [targetType, setTargetType] = useState<AuditTargetType | "">("");
  const [offset, setOffset] = useState(0);

  const { data, error, loading } = useApi(
    async (client, signal) => {
      const [events, monitors, channels, windows] = await Promise.all([
        client.listAuditEvents({ targetType: targetType || undefined, limit: AUDIT_PAGE_SIZE, offset }, signal),
        client.listMonitors(signal),
        client.listChannels(signal),
        client.listMaintenance({ limit: 100 }, signal),
      ]);
      // Only targets known to exist get a link: a deleted one keeps its name.
      const existing = new Set([
        ...monitors.map((m) => m.id),
        ...channels.map((c) => c.id),
        ...windows.data.map((w) => w.id),
      ]);
      return { events: events.data, existing };
    },
    [targetType, offset],
  );

  const typeLabel = (type: AuditTargetType) => TARGET_TYPES.find((t) => t.value === type)?.label ?? type;

  return (
    <section>
      <header className="detail-header">
        <h2>Audit log</h2>
      </header>
      <p className="muted">
        Changes to monitors, channels, maintenance windows and API keys, newest first. Only the names of changed fields
        are kept, never their values.
      </p>
      <div className="field inline-field">
        <label htmlFor="audit-target">Target</label>
        <select
          id="audit-target"
          value={targetType}
          onChange={(event) => {
            setTargetType(event.target.value as AuditTargetType | "");
            setOffset(0);
          }}
        >
          <option value="">All</option>
          {TARGET_TYPES.map((t) => (
            <option key={t.value} value={t.value}>
              {t.label}
            </option>
          ))}
        </select>
      </div>
      <ErrorNotice error={error} />
      {loading && !data && <p className="muted">Loading…</p>}
      {data && data.events.length === 0 && <p className="muted">No changes recorded.</p>}
      {data && data.events.length > 0 && (
        <table className="audit">
          <thead>
            <tr>
              <th>Time</th>
              <th>Key</th>
              <th>Action</th>
              <th>Target</th>
              <th>Changed fields</th>
            </tr>
          </thead>
          <tbody>
            {data.events.map((event) => {
              const link = data.existing.has(event.target_id) ? targetLink(event) : undefined;
              return (
                <tr key={event.id}>
                  <td className="nowrap">{formatDateTime(event.occurred_at)}</td>
                  <td>
                    {event.actor === "cli" ? (
                      <span className="muted">Command line</span>
                    ) : (
                      <span title={event.actor_key_id ?? undefined}>{event.actor_key_name}</span>
                    )}
                  </td>
                  <td>{describeAction(event.action)}</td>
                  <td>
                    {link ? <Link to={link}>{event.target_name}</Link> : event.target_name}
                    <span className="muted"> · {typeLabel(event.target_type)}</span>
                  </td>
                  <td className="mono">{event.fields.length > 0 ? event.fields.join(", ") : "–"}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      )}
      {data && (offset > 0 || data.events.length === AUDIT_PAGE_SIZE) && (
        <div className="toolbar pager">
          <button type="button" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - AUDIT_PAGE_SIZE))}>
            Newer
          </button>
          <button
            type="button"
            disabled={data.events.length < AUDIT_PAGE_SIZE}
            onClick={() => setOffset(offset + AUDIT_PAGE_SIZE)}
          >
            Older
          </button>
        </div>
      )}
    </section>
  );
}
