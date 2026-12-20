import { useEffect, useState } from "react";
import { ApiError } from "../api/client";
import type { StatusDay, StatusMonitor, StatusPage as Page } from "../api/types";
import { useAuth } from "../auth";
import { ErrorNotice } from "../components/ErrorNotice";
import { formatDateTime, formatDuration, formatPercent } from "../format";

// Reloaded every minute; the API caches the page for 30 seconds.
const REFRESH_MS = 60_000;

const OVERALL: Record<Page["status"], string> = {
  operational: "All systems operational",
  partial_outage: "Partial outage",
  major_outage: "Major outage",
};

const MONITOR: Record<Page["monitors"][number]["status"], string> = {
  operational: "Operational",
  down: "Down",
  paused: "Paused",
  maintenance: "Maintenance",
};

// dayClass colours a day by its availability; grey without checks.
export function dayClass(day: StatusDay): string {
  if (day.availability === null) return "day none";
  if (day.availability >= 0.999) return "day ok";
  if (day.availability >= 0.99) return "day warn";
  return "day bad";
}

// ratio formats a 0..1 share as a percentage.
function ratio(value: number | null): string {
  return formatPercent(value === null ? null : value * 100);
}

function dayLabel(day: StatusDay): string {
  if (day.availability === null) return `${day.date}: no data`;
  return `${day.date}: ${ratio(day.availability)} (${day.failures} of ${day.checks} checks failed)`;
}

// Route /status: the public status page (ADR-0013), shown without an API key.
export function StatusPage() {
  const { publicClient } = useAuth();
  const [page, setPage] = useState<Page>();
  const [error, setError] = useState<ApiError>();

  useEffect(() => {
    const controller = new AbortController();
    const load = async () => {
      try {
        setPage(await publicClient.statusPage(controller.signal));
        setError(undefined);
      } catch (failure) {
        if (controller.signal.aborted) return;
        if (failure instanceof ApiError) setError(failure);
        else throw failure;
      }
    };
    void load();
    const timer = setInterval(() => void load(), REFRESH_MS);
    return () => {
      controller.abort();
      clearInterval(timer);
    };
  }, [publicClient]);

  return (
    <section className="status-page">
      <h2>Service status</h2>
      <ErrorNotice error={error} />
      {!page ? (
        !error && <p className="muted">Loading…</p>
      ) : (
        <>
          <p className={`overall ${page.status}`} role="status">
            {OVERALL[page.status]}
          </p>
          {page.maintenance.length > 0 && (
            <div className="notice maintenance">
              <strong>Scheduled maintenance</strong>
              <ul>
                {page.maintenance.map((window) => (
                  <li key={`${window.title}-${window.starts_at}`}>
                    {window.title} ({window.monitors.join(", ")}):{" "}
                    {new Date(window.starts_at) <= new Date(page.updated_at) ? "in progress, until" : `${formatDateTime(window.starts_at)} to`}{" "}
                    {formatDateTime(window.ends_at)}
                  </li>
                ))}
              </ul>
            </div>
          )}
          {page.monitors.length === 0 ? (
            <p className="muted">No services are listed yet.</p>
          ) : (
            groupMonitors(page.monitors).map(({ group, monitors }, _index, groups) => (
              <div key={group ?? ""} className="status-group">
                {groups.length > 1 && <h3>{group ?? "Other services"}</h3>}
                <ul className="status-monitors">
                  {monitors.map((monitor) => (
                    <li key={monitor.name}>
                      <div className="status-row">
                        <strong>{monitor.name}</strong>
                        <span className={`state ${monitor.status}`}>{MONITOR[monitor.status]}</span>
                      </div>
                      <ol className="days" aria-label={`${monitor.name}, availability per day over 90 days`}>
                        {monitor.days.map((day) => (
                          <li key={day.date} className={dayClass(day)} title={dayLabel(day)} aria-label={dayLabel(day)} />
                        ))}
                      </ol>
                      <div className="status-row muted">
                        <span>90 days ago</span>
                        <span>{ratio(monitor.uptime)} uptime</span>
                        <span>Today</span>
                      </div>
                    </li>
                  ))}
                </ul>
              </div>
            ))
          )}

          <h3>Recent incidents</h3>
          {page.incidents.length === 0 ? (
            <p className="muted">No incidents in the last 14 days.</p>
          ) : (
            <ul className="status-incidents">
              {page.incidents.map((incident) => (
                <li key={`${incident.monitor}-${incident.opened_at}`}>
                  <strong>{incident.monitor}</strong> was down from {formatDateTime(incident.opened_at)}
                  {incident.resolved_at
                    ? `, for ${formatDuration(incident.opened_at, incident.resolved_at)}.`
                    : <> — <strong>ongoing</strong>.</>}
                </li>
              ))}
            </ul>
          )}
          <p className="muted">Updated {formatDateTime(page.updated_at)}. Times in your time zone.</p>
        </>
      )}
    </section>
  );
}

// groupMonitors splits the page's monitors, which the API orders by group,
// into consecutive runs of one group (ADR-0022). Ungrouped ones come last.
export function groupMonitors(monitors: StatusMonitor[]): { group: string | null; monitors: StatusMonitor[] }[] {
  const groups: { group: string | null; monitors: StatusMonitor[] }[] = [];
  for (const monitor of monitors) {
    const last = groups.at(-1);
    if (last && last.group === monitor.group) last.monitors.push(monitor);
    else groups.push({ group: monitor.group, monitors: [monitor] });
  }
  return groups;
}
