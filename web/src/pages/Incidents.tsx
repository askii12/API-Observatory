import { Link } from "react-router";
import { Acknowledgement } from "../components/Acknowledgement";
import { ErrorNotice } from "../components/ErrorNotice";
import { formatDateTime, formatDuration, formatIncidentKind } from "../format";
import { useApi } from "../useApi";

export function Incidents() {
  const { data, error, loading, reload } = useApi(async (client, signal) => {
    const [open, monitors] = await Promise.all([
      client.listOpenIncidents(signal),
      client.listMonitors(signal),
    ]);
    const names = new Map(monitors.map((monitor) => [monitor.id, monitor.name]));
    return open.data.map((incident) => ({ incident, name: names.get(incident.monitor_id) }));
  }, []);

  return (
    <section>
      <h2>Open incidents</h2>
      <ErrorNotice error={error} />
      {loading && !data && <p className="muted">Loading…</p>}
      {data && data.length === 0 && <p className="muted">No open incidents.</p>}
      {data && data.length > 0 && (
        <table>
          <thead>
            <tr>
              <th>Monitor</th>
              <th>Kind</th>
              <th>Opened</th>
              <th>Duration</th>
              <th>Last error</th>
              <th>Acknowledged</th>
            </tr>
          </thead>
          <tbody>
            {data.map(({ incident, name }) => (
              <tr key={incident.id}>
                <td>
                  <Link to={`/monitors/${incident.monitor_id}`}>{name ?? incident.monitor_id}</Link>
                </td>
                <td>{formatIncidentKind(incident.kind)}</td>
                <td>{formatDateTime(incident.opened_at)}</td>
                <td>{formatDuration(incident.opened_at, incident.resolved_at)}</td>
                <td className="error-text">{incident.last_error ?? "–"}</td>
                <td>
                  <Acknowledgement incident={incident} onAcknowledged={reload} />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}
