import { useState } from "react";
import { Link, useParams } from "react-router";
import { RANGES, type AnalyticsRange } from "../api/client";
import { AvailabilityChart, LatencyChart } from "../components/charts";
import { ErrorNotice } from "../components/ErrorNotice";
import { monitorState, StatusBadge } from "../components/StatusBadge";
import { formatDateTime, formatDuration, formatMs, formatPercent, formatRelative } from "../format";
import { useApi } from "../useApi";

function plural(count: number, one: string, many = `${one}s`): string {
  return `${count} ${count === 1 ? one : many}`;
}

export function MonitorDetail() {
  const { id = "" } = useParams();
  const [range, setRange] = useState<AnalyticsRange>("24h");

  const overview = useApi(
    async (client, signal) => {
      const [monitor, results, incidents] = await Promise.all([
        client.getMonitor(id, signal),
        client.listResults(id, 20, signal),
        client.listMonitorIncidents(id, 10, signal),
      ]);
      return { monitor, results: results.data, incidents: incidents.data };
    },
    [id],
  );
  const analytics = useApi((client, signal) => client.getAnalytics(id, range, signal), [id, range], 60_000);

  if (overview.error?.status === 404 || overview.error?.status === 400) {
    return (
      <section>
        <p className="error">Monitor not found.</p>
        <Link to="/">Back to monitors</Link>
      </section>
    );
  }
  if (!overview.data) {
    return (
      <section>
        <ErrorNotice error={overview.error} />
        <p className="muted">Loading…</p>
      </section>
    );
  }

  const { monitor, results, incidents } = overview.data;
  const open = incidents.some((incident) => incident.resolved_at === null);
  const metrics = analytics.data?.metrics;

  return (
    <section>
      <p>
        <Link to="/">← Monitors</Link>
      </p>
      <header className="detail-header">
        <h2>{monitor.name}</h2>
        <StatusBadge state={monitorState(monitor.enabled, open, results[0]?.status)} />
      </header>
      <p className="url">{monitor.url}</p>
      <p className="muted">
        Every {monitor.interval_seconds} s, timeout {monitor.timeout_ms} ms. Alerts{" "}
        {monitor.alerts_enabled
          ? `after ${plural(monitor.failure_threshold, "failure")} in a row, resolved after ${plural(monitor.recovery_threshold, "success", "successes")}`
          : "off"}
        .
      </p>
      <ErrorNotice error={overview.error} />

      <div className="range" role="group" aria-label="Range">
        {(Object.keys(RANGES) as AnalyticsRange[]).map((key) => (
          <button key={key} type="button" aria-pressed={range === key} onClick={() => setRange(key)}>
            {key === "24h" ? "24 hours" : "7 days"}
          </button>
        ))}
      </div>
      <ErrorNotice error={analytics.error} />
      {metrics && (
        <dl className="stats">
          <div>
            <dt>Availability</dt>
            <dd>{formatPercent(metrics.success_rate)}</dd>
          </div>
          <div>
            <dt>Checks</dt>
            <dd>
              {metrics.total_checks} <span className="muted">({metrics.failed_checks} failed)</span>
            </dd>
          </div>
          <div>
            <dt>p50 / p95</dt>
            <dd>
              {metrics.latency ? `${formatMs(metrics.latency.p50_ms)} / ${formatMs(metrics.latency.p95_ms)}` : "–"}
            </dd>
          </div>
        </dl>
      )}
      {analytics.data && (
        <>
          <h3>Availability</h3>
          <AvailabilityChart buckets={analytics.data.availability_timeline} />
          <h3>Latency</h3>
          <LatencyChart buckets={analytics.data.latency_timeline} />
        </>
      )}

      <h3>Incidents</h3>
      {incidents.length === 0 ? (
        <p className="muted">No incidents.</p>
      ) : (
        <table>
          <thead>
            <tr>
              <th>Opened</th>
              <th>Duration</th>
              <th>Status</th>
              <th>Last error</th>
            </tr>
          </thead>
          <tbody>
            {incidents.map((incident) => (
              <tr key={incident.id}>
                <td>{formatDateTime(incident.opened_at)}</td>
                <td>{formatDuration(incident.opened_at, incident.resolved_at)}</td>
                <td>{incident.resolved_at ? "Resolved" : <strong>Open</strong>}</td>
                <td className="error-text">{incident.last_error ?? "–"}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      <h3>Recent checks</h3>
      {results.length === 0 ? (
        <p className="muted">No checks yet.</p>
      ) : (
        <table>
          <thead>
            <tr>
              <th>When</th>
              <th>Result</th>
              <th className="num">Latency</th>
              <th>Details</th>
            </tr>
          </thead>
          <tbody>
            {results.map((result) => (
              <tr key={result.id}>
                <td title={formatDateTime(result.checked_at)}>{formatRelative(result.checked_at)}</td>
                <td>
                  <span className={result.status === "success" ? "ok-text" : "error-text"}>
                    {result.status === "success" ? "OK" : "Failed"}
                  </span>
                  {result.status_code !== undefined && <span className="muted"> {result.status_code}</span>}
                </td>
                <td className="num">{formatMs(result.latency_ms)}</td>
                <td className="error-text">{result.error_message ?? ""}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}
