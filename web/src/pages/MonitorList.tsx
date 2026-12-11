import { Link } from "react-router";
import { useAuth } from "../auth";
import type { Incident, Monitor, ProbeResult } from "../api/types";
import { ErrorNotice } from "../components/ErrorNotice";
import { monitorState, StatusBadge, type MonitorState } from "../components/StatusBadge";
import { formatMs, formatRelative } from "../format";
import { useApi } from "../useApi";

interface Row {
  monitor: Monitor;
  last: ProbeResult | undefined;
  state: MonitorState;
}

// Problems first, then by name.
const ORDER: Record<MonitorState, number> = { down: 0, failing: 1, pending: 2, up: 3, paused: 4 };

export function MonitorList() {
  const { role } = useAuth();
  const { data, error, loading } = useApi(async (client, signal) => {
    const [monitors, open] = await Promise.all([
      client.listMonitors(signal),
      client.listOpenIncidents(signal),
    ]);
    // One request per monitor for its latest result: fine for the tens of
    // monitors this project targets.
    const latest = await Promise.all(
      monitors.map((monitor) => client.listResults(monitor.id, 1, signal)),
    );
    // Burn-rate incidents (ADR-0009) do not make a monitor Down.
    const down = new Set(
      open.data.filter((incident: Incident) => incident.kind === "down").map((incident: Incident) => incident.monitor_id),
    );

    return monitors
      .map((monitor, index): Row => {
        const last = latest[index]?.data[0];
        return { monitor, last, state: monitorState(monitor.enabled, down.has(monitor.id), last?.status) };
      })
      .sort((a, b) => ORDER[a.state] - ORDER[b.state] || a.monitor.name.localeCompare(b.monitor.name));
  }, []);

  return (
    <section>
      <header className="detail-header">
        <h2>Monitors</h2>
        {role === "admin" && (
          <div className="toolbar">
            <Link className="button primary" to="/monitors/new">
              New monitor
            </Link>
          </div>
        )}
      </header>
      <ErrorNotice error={error} />
      {loading && !data && <p className="muted">Loading…</p>}
      {data && data.length === 0 && (
        <p className="muted">No monitors yet.</p>
      )}
      {data && data.length > 0 && (
        <table>
          <thead>
            <tr>
              <th>Status</th>
              <th>Name</th>
              <th>URL</th>
              <th>Last check</th>
              <th className="num">Latency</th>
            </tr>
          </thead>
          <tbody>
            {data.map(({ monitor, last, state }) => (
              <tr key={monitor.id}>
                <td>
                  <StatusBadge state={state} />
                </td>
                <td>
                  <Link to={`/monitors/${monitor.id}`}>{monitor.name}</Link>
                </td>
                <td className="url">{monitor.url}</td>
                <td title={last?.checked_at}>{last ? formatRelative(last.checked_at) : "–"}</td>
                <td className="num">{last ? formatMs(last.latency_ms) : "–"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}
