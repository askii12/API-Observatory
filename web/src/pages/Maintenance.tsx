import { useState } from "react";
import { Link } from "react-router";
import { ApiError } from "../api/client";
import type { MaintenanceState, MaintenanceWindow } from "../api/types";
import { useAuth } from "../auth";
import { ErrorNotice } from "../components/ErrorNotice";
import { formatDateTime, formatDuration } from "../format";
import { useApi } from "../useApi";

const SECTIONS: { state: MaintenanceState; title: string; empty: string }[] = [
  { state: "active", title: "Active", empty: "No maintenance now." },
  { state: "upcoming", title: "Upcoming", empty: "Nothing planned." },
  { state: "ended", title: "Past", empty: "No past windows." },
];

// Route /maintenance: maintenance windows (ADR-0016). Everyone reads them;
// admins plan, change and delete them.
export function Maintenance() {
  const { client, role, signOut } = useAuth();
  const windows = useApi((c, signal) => c.listMaintenance({}, signal), []);
  const monitors = useApi((c, signal) => c.listMonitors(signal), []);
  const [actionError, setActionError] = useState<ApiError>();
  const admin = role === "admin";

  const names = new Map((monitors.data ?? []).map((m) => [m.id, m.name]));
  const monitorNames = (window: MaintenanceWindow) =>
    window.monitor_ids.map((id) => names.get(id) ?? "deleted monitor").join(", ");

  const remove = async (window: MaintenanceWindow) => {
    const note = window.state === "active" ? " It stops covering its monitors at once." : "";
    if (!globalThis.confirm(`Delete "${window.title}"?${note}`)) return;
    setActionError(undefined);
    try {
      await client!.deleteMaintenance(window.id);
      windows.reload();
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) signOut();
      else if (error instanceof ApiError) setActionError(error);
      else throw error;
    }
  };

  return (
    <section>
      <header className="detail-header">
        <h2>Maintenance</h2>
        {admin && (
          <div className="toolbar">
            <Link className="button primary" to="/maintenance/new">
              New window
            </Link>
          </div>
        )}
      </header>
      <p className="muted">
        While a window is active, no incident opens for its monitors, and their checks count neither for nor against
        availability and the SLO.
      </p>
      <ErrorNotice error={windows.error ?? monitors.error} />
      <ErrorNotice error={actionError} />
      {windows.loading && !windows.data && <p className="muted">Loading…</p>}
      {windows.data &&
        SECTIONS.map((section) => {
          const rows = windows.data!.data.filter((w) => w.state === section.state);
          return (
            <div key={section.state}>
              <h3>{section.title}</h3>
              {rows.length === 0 ? (
                <p className="muted">{section.empty}</p>
              ) : (
                <table>
                  <thead>
                    <tr>
                      <th>Title</th>
                      <th>Starts</th>
                      <th>Duration</th>
                      <th>Monitors</th>
                      {admin && <th>Actions</th>}
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((window) => (
                      <tr key={window.id}>
                        <td>{window.title}</td>
                        <td>{formatDateTime(window.starts_at)}</td>
                        <td>{formatDuration(window.starts_at, window.ends_at)}</td>
                        <td>{monitorNames(window)}</td>
                        {admin && (
                          <td>
                            <div className="row-actions">
                              {window.state !== "ended" && <Link to={`/maintenance/${window.id}/edit`}>Edit</Link>}
                              <button type="button" className="link danger" onClick={() => void remove(window)}>
                                Delete
                              </button>
                            </div>
                          </td>
                        )}
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </div>
          );
        })}
    </section>
  );
}
