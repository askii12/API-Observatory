import { Fragment, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { ApiError, RANGES, type AnalyticsRange } from "../api/client";
import { monitorInput, type MaintenanceWindow } from "../api/types";
import { useAuth } from "../auth";
import { AvailabilityChart, LatencyChart } from "../components/charts";
import { SLOCard } from "../components/SLOCard";
import { Acknowledgement } from "../components/Acknowledgement";
import { ErrorNotice } from "../components/ErrorNotice";
import { monitorState, StatusBadge } from "../components/StatusBadge";
import { formatDateTime, formatDuration, formatIncidentKind, formatMs, formatPercent, formatRelative } from "../format";
import { useApi } from "../useApi";

function plural(count: number, one: string, many = `${one}s`): string {
  return `${count} ${count === 1 ? one : many}`;
}

export function MonitorDetail() {
  const { id = "" } = useParams();
  const [range, setRange] = useState<AnalyticsRange>("24h");
  const { client, role, signOut } = useAuth();
  const navigate = useNavigate();
  const [actionError, setActionError] = useState<ApiError>();
  const [busy, setBusy] = useState(false);

  const overview = useApi(
    async (client, signal) => {
      const [monitor, results, incidents, open] = await Promise.all([
        client.getMonitor(id, signal),
        client.listResults(id, 20, signal),
        client.listMonitorIncidents(id, 10, signal),
        client.listOpenMonitorIncidents(id, signal),
      ]);
      // A latency anomaly (ADR-0010) is shown above the latency chart.
      const anomaly = open.data.find((incident) => incident.kind === "latency_anomaly" && incident.resolved_at === null);
      return { monitor, results: results.data, incidents: incidents.data, anomaly };
    },
    [id],
  );
  const analytics = useApi((client, signal) => client.getAnalytics(id, range, signal), [id, range], 60_000);
  // Optional: the page works without it, so its errors are not shown.
  const locations = useApi((client, signal) => client.listMonitorLocations(id, signal), [id], 60_000);
  // Optional too: active and upcoming maintenance windows (ADR-0016).
  const maintenance = useApi((client, signal) => client.listMaintenance({ monitorId: id, limit: 20 }, signal), [id], 60_000);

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

  const { monitor, results, incidents, anomaly } = overview.data;

  // Runs a change, then shows its error or reloads the page data.
  const act = async (change: () => Promise<void>) => {
    setBusy(true);
    setActionError(undefined);
    try {
      await change();
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) signOut();
      else if (error instanceof ApiError) setActionError(error);
      else throw error;
    } finally {
      setBusy(false);
    }
  };

  // Each summary is a billed Claude API call (ADR-0012).
  const summarize = (incidentId: string) =>
    act(async () => {
      await client!.summarizeIncident(incidentId);
      overview.reload();
    });

  const toggleEnabled = () =>
    act(async () => {
      await client!.updateMonitor(monitor.id, { ...monitorInput(monitor), enabled: !monitor.enabled });
      overview.reload();
    });

  const remove = () => {
    if (!window.confirm(`Delete "${monitor.name}"? Its probe results and incidents are deleted too. This cannot be undone.`)) return;
    void act(async () => {
      await client!.deleteMonitor(monitor.id);
      navigate("/");
    });
  };
  // Only a down incident makes the monitor Down; burn-rate ones show on the
  // SLO card.
  const open = incidents.some((incident) => incident.resolved_at === null && incident.kind === "down");
  const metrics = analytics.data?.metrics;
  // With one location (the usual deployment) there is nothing to compare.
  const activeLocations = locations.data?.data ?? [];
  const multiLocation = new Set(results.map((result) => result.location)).size > 1;

  return (
    <section>
      <p>
        <Link to="/">← Monitors</Link>
      </p>
      <header className="detail-header">
        <h2>{monitor.name}</h2>
        <StatusBadge state={monitorState(monitor.enabled, open, results[0]?.status)} />
        {monitor.public && (
          <Link className="public-badge" to="/status" title="Shown on the public status page">
            Public{monitor.public_name ? `: ${monitor.public_name}` : ""}
          </Link>
        )}
        {role === "admin" && (
          <div className="toolbar">
            <Link className="button" to={`/monitors/${monitor.id}/edit`}>
              Edit
            </Link>
            <button type="button" disabled={busy} onClick={() => void toggleEnabled()}>
              {monitor.enabled ? "Pause" : "Resume"}
            </button>
            <button type="button" className="danger" disabled={busy} onClick={remove}>
              Delete
            </button>
          </div>
        )}
      </header>
      <ErrorNotice error={actionError} />
      <p className="url">{monitor.url}</p>
      <Expectations codes={monitor.expected_status_codes} bodyContains={monitor.body_contains} />
      <RequestSummary method={monitor.method} headers={monitor.headers.map((h) => h.name)} />
      {monitor.tags.length > 0 && (
        <p className="tags">
          {monitor.tags.map((tag) => (
            <Link key={tag} className="tag" to={`/?${new URLSearchParams({ tag })}`}>
              {tag}
            </Link>
          ))}
        </p>
      )}
      <p className="muted">
        Every {monitor.interval_seconds} s, timeout {monitor.timeout_ms} ms. Alerts{" "}
        {monitor.alerts_enabled
          ? `after ${plural(monitor.failure_threshold, "failure")} in a row, resolved after ${plural(monitor.recovery_threshold, "success", "successes")}`
          : "off"}
        .
      </p>
      <ErrorNotice error={overview.error} />

      {activeLocations.length > 1 && (
        <>
          <h3>Locations</h3>
          <table className="locations">
            <thead>
              <tr>
                <th>Location</th>
                <th>State</th>
                <th>Last check</th>
                <th className="num">Latency</th>
              </tr>
            </thead>
            <tbody>
              {activeLocations.map((location) => (
                <tr key={location.location}>
                  <td>{location.location}</td>
                  <td>{location.down ? <strong className="error-text">Down</strong> : <span className="ok-text">Up</span>}</td>
                  <td>
                    {location.last_check ? (
                      <>
                        <span className={location.last_check.status === "success" ? "ok-text" : "error-text"}>
                          {location.last_check.status === "success" ? "OK" : "Failed"}
                        </span>{" "}
                        <span className="muted" title={formatDateTime(location.last_check.checked_at)}>
                          {formatRelative(location.last_check.checked_at)}
                        </span>
                      </>
                    ) : (
                      <span className="muted">No checks yet</span>
                    )}
                  </td>
                  <td className="num">{location.last_check ? formatMs(location.last_check.latency_ms) : "–"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}

      <MaintenanceNotice windows={(maintenance.data?.data ?? []).filter((w) => w.state !== "ended")} />
      <CertificateNotice
        expiresAt={results.find((result) => result.tls_expires_at)?.tls_expires_at}
        thresholdDays={monitor.tls_expiry_days}
      />

      {monitor.slo_target !== null && <SLOCard monitorId={monitor.id} />}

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
          {anomaly && (
            <p className="anomaly" role="status">
              <strong>Latency anomaly</strong>, opened {formatRelative(anomaly.opened_at)}
              {anomaly.last_error && <span className="muted">: {anomaly.last_error}</span>}
            </p>
          )}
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
              <th>Kind</th>
              <th>Opened</th>
              <th>Duration</th>
              <th>Status</th>
              <th>Last error</th>
            </tr>
          </thead>
          <tbody>
            {incidents.map((incident) => (
              <Fragment key={incident.id}>
                <tr className={incident.summary || role === "admin" ? "has-summary" : undefined}>
                  <td>{formatIncidentKind(incident.kind)}</td>
                  <td>{formatDateTime(incident.opened_at)}</td>
                  <td>{formatDuration(incident.opened_at, incident.resolved_at)}</td>
                  <td>
                    {incident.resolved_at ? "Resolved" : <strong>Open</strong>}{" "}
                    <Acknowledgement incident={incident} onAcknowledged={overview.reload} />
                  </td>
                  <td className="error-text">{incident.last_error ?? "–"}</td>
                </tr>
                {(incident.summary || role === "admin") && (
                  <tr className="summary-row">
                    <td colSpan={5}>
                      {incident.summary && (
                        <p className="summary">
                          {incident.summary}{" "}
                          <span className="muted">
                            AI summary, {incident.summary_model}, {formatRelative(incident.summary_created_at!)}
                          </span>
                        </p>
                      )}
                      {role === "admin" && (
                        <button type="button" className="small" disabled={busy} onClick={() => void summarize(incident.id)}>
                          {incident.summary ? "Summarise again" : "Summarise"}
                        </button>
                      )}
                    </td>
                  </tr>
                )}
              </Fragment>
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
              {multiLocation && <th>Location</th>}
              <th>Result</th>
              <th className="num">Latency</th>
              <th>Details</th>
            </tr>
          </thead>
          <tbody>
            {results.map((result) => (
              <tr key={result.id}>
                <td title={formatDateTime(result.checked_at)}>{formatRelative(result.checked_at)}</td>
                {multiLocation && <td>{result.location}</td>}
                <td>
                  <span className={result.status === "success" ? "ok-text" : "error-text"}>
                    {result.status === "success" ? "OK" : "Failed"}
                  </span>
                  {result.status_code !== undefined && <span className="muted"> {result.status_code}</span>}
                  {result.maintenance && (
                    <span className="muted" title="Made in a maintenance window: not counted in availability or the SLO">
                      {" "}
                      · maintenance
                    </span>
                  )}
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

// MaintenanceNotice lists the monitor's active and upcoming maintenance
// windows, soonest first (ADR-0016).
function MaintenanceNotice({ windows }: { windows: MaintenanceWindow[] }) {
  if (windows.length === 0) return null;
  const sorted = [...windows].sort((a, b) => a.starts_at.localeCompare(b.starts_at));
  return (
    <div className="notice maintenance" role="status">
      <strong>Maintenance</strong>
      <ul>
        {sorted.map((window) => (
          <li key={window.id}>
            {window.title}: {window.state === "active" ? "now, until" : `${formatDateTime(window.starts_at)} to`}{" "}
            {formatDateTime(window.ends_at)}
          </li>
        ))}
      </ul>
      <p className="muted">No incident opens while a window is active; its checks are not counted in availability.</p>
    </div>
  );
}

const DAY_MS = 24 * 60 * 60 * 1000;

// CertificateNotice shows when the TLS certificate seen by the latest check
// that recorded one expires (ADR-0017), highlighted within the monitor's
// warning threshold.
export function CertificateNotice({
  expiresAt,
  thresholdDays,
  now = new Date(),
}: {
  expiresAt: string | undefined;
  thresholdDays: number;
  now?: Date;
}) {
  if (!expiresAt) return null;
  const left = new Date(expiresAt).getTime() - now.getTime();
  const days = Math.floor(left / DAY_MS);
  const expiring = thresholdDays > 0 && left <= thresholdDays * DAY_MS;
  const when = days < 1 ? "in less than a day" : `in ${plural(days, "day")}`;
  return (
    <p className={`notice certificate${expiring ? " expiring" : ""}`} role="status">
      {left <= 0
        ? `Certificate expired ${formatDateTime(expiresAt)}`
        : `Certificate expires ${formatDateTime(expiresAt)} (${when})`}
    </p>
  );
}

// Expectations lists the monitor's response assertions (ADR-0019), when it
// has any beyond the default of any 2xx or 3xx.
export function Expectations({ codes, bodyContains }: { codes: number[]; bodyContains: string | null }) {
  if (codes.length === 0 && bodyContains === null) return null;
  return (
    <p className="expectations muted">
      Expects {codes.length > 0 ? <span className="mono">{codes.join(", ")}</span> : "any 2xx or 3xx"}
      {bodyContains !== null && (
        <>
          {" "}
          with <span className="mono">{bodyContains}</span> in the body
        </>
      )}
    </p>
  );
}

// RequestSummary names the method and headers a check sends (ADR-0021),
// when they differ from a plain GET. Header values are never returned.
export function RequestSummary({ method, headers }: { method: string; headers: string[] }) {
  if (method === "GET" && headers.length === 0) return null;
  return (
    <p className="expectations muted">
      Sends <span className="mono">{method}</span>
      {headers.length > 0 && (
        <>
          {" "}
          with <span className="mono">{headers.join(", ")}</span>
        </>
      )}
    </p>
  );
}
