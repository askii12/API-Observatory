import type { SLOReport } from "../api/types";
import { formatDateTime, formatPercent } from "../format";
import { useApi } from "../useApi";
import { ErrorNotice } from "./ErrorNotice";

const DAY_MS = 24 * 3600_000;

export function formatBurnRate(rate: number | null): string {
  if (rate === null) return "–";
  return `×${rate < 10 ? rate.toFixed(2) : Math.round(rate)}`;
}

// 1 spends the budget exactly over the window; 14.4 spends 2% of a 28-day
// budget per hour, the usual threshold for paging.
export function burnLevel(rate: number | null): "none" | "ok" | "warn" | "bad" {
  if (rate === null) return "none";
  if (rate >= 14.4) return "bad";
  if (rate > 1) return "warn";
  return "ok";
}

function formatCount(value: number): string {
  return Number.isInteger(value) ? String(value) : value.toFixed(1);
}

export function budgetText(report: SLOReport): string {
  const { remaining_ratio: ratio, allowed_failures: allowed } = report.error_budget;
  if (ratio === null) return "No checks in the window yet.";
  if (ratio < 0) {
    return `Budget overspent: ${report.failed_checks} failed checks against ${formatCount(allowed)} allowed.`;
  }
  return `${Math.floor(ratio * 100)}% of the error budget left: ${report.failed_checks} of ${formatCount(
    allowed,
  )} allowed failed checks used.`;
}

// SLOCard shows a monitor's availability SLO (ADR-0008).
export function SLOCard({ monitorId }: { monitorId: string }) {
  const { data, error } = useApi((client, signal) => client.getSLO(monitorId, signal), [monitorId], 60_000);

  if (!data) return <ErrorNotice error={error} />;

  const ratio = data.error_budget.remaining_ratio;
  const met = data.availability !== null && data.availability >= data.target;
  // A day of slack: the oldest check is rarely exactly at the window start.
  const partial =
    data.data_from !== null && Date.parse(data.data_from) - Date.parse(data.window_start) > DAY_MS;

  return (
    <div className="slo">
      <div className="slo-head">
        <h3>SLO</h3>
        <span className="muted">
          {data.target}% of checks succeed over 28 days
        </span>
      </div>
      <ErrorNotice error={error} />
      <dl className="stats">
        <div>
          <dt>Availability, 28 days</dt>
          <dd className={data.availability === null ? "" : met ? "ok-text" : "error-text"}>
            {formatPercent(data.availability)}
          </dd>
        </div>
        <div className="slo-budget">
          <dt>Error budget</dt>
          <dd>
            <div
              className="budget-bar"
              role="meter"
              aria-label="Error budget left"
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={ratio === null ? undefined : Math.max(0, Math.round(ratio * 100))}
            >
              <span
                className={`budget-fill ${ratio !== null && ratio < 0.25 ? "low" : ""}`}
                style={{ width: `${ratio === null ? 0 : Math.min(1, Math.max(0, ratio)) * 100}%` }}
              />
            </div>
            <p className="budget-text">{budgetText(data)}</p>
          </dd>
        </div>
      </dl>
      <div className="burn-rates" aria-label="Burn rates">
        {data.burn_rates.map((rate) => (
          <div key={rate.period} className={`burn burn-${burnLevel(rate.burn_rate)}`}>
            <span className="muted">{rate.period.replace(/0m0s$/, "").replace(/h$/, " h")}</span>
            <strong>{formatBurnRate(rate.burn_rate)}</strong>
          </div>
        ))}
        <p className="hint">Burn rate: how fast the budget is used. ×1 spends it exactly in 28 days.</p>
      </div>
      {partial && (
        <p className="hint">
          Only checks since {formatDateTime(data.data_from!)} are counted: the monitor is newer, or probe results are kept
          for less than 28 days.
        </p>
      )}
    </div>
  );
}
