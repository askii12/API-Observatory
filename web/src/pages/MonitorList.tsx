import { Link, useSearchParams } from "react-router";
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
  // The tag filter lives in the URL, so a filtered list can be shared
  // (ADR-0022). Every tag must match.
  const [params, setParams] = useSearchParams();
  const filter = params.getAll("tag");
  const filterKey = filter.join("\n");
  const setFilter = (tags: string[]) => setParams(new URLSearchParams(tags.map((tag) => ["tag", tag])));
  const addTag = (tag: string) => {
    if (!filter.includes(tag)) setFilter([...filter, tag]);
  };

  const { data, error, loading } = useApi(async (client, signal) => {
    const [monitors, open] = await Promise.all([
      client.listMonitors(signal, filter),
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
  }, [filterKey]);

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
      {filter.length > 0 && (
        <div className="tag-filter" role="group" aria-label="Tag filter">
          <span className="muted">Tagged</span>
          {filter.map((tag) => (
            <button
              key={tag}
              type="button"
              className="tag"
              aria-label={`Remove ${tag} from the filter`}
              onClick={() => setFilter(filter.filter((t) => t !== tag))}
            >
              {tag} ×
            </button>
          ))}
          <button type="button" className="link" onClick={() => setFilter([])}>
            Clear
          </button>
        </div>
      )}
      <ErrorNotice error={error} />
      {loading && !data && <p className="muted">Loading…</p>}
      {data && data.length === 0 && (
        <p className="muted">{filter.length > 0 ? "No monitors have all of these tags." : "No monitors yet."}</p>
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
                  {monitor.tags.length > 0 && (
                    <span className="tags">
                      {monitor.tags.map((tag) => (
                        <button
                          key={tag}
                          type="button"
                          className="tag"
                          aria-pressed={filter.includes(tag)}
                          title={`Show monitors tagged ${tag}`}
                          onClick={() => addTag(tag)}
                        >
                          {tag}
                        </button>
                      ))}
                    </span>
                  )}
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
