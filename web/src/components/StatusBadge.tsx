export type MonitorState = "up" | "failing" | "down" | "paused" | "pending";

const LABELS: Record<MonitorState, string> = {
  up: "Up",
  failing: "Failing",
  down: "Down",
  paused: "Paused",
  pending: "No data",
};

// down: an open down incident; failing: the last probe failed, but not yet
// enough times in a row to open one.
export function monitorState(
  enabled: boolean,
  hasOpenIncident: boolean,
  lastStatus: "success" | "failure" | undefined,
): MonitorState {
  if (hasOpenIncident) return "down";
  if (!enabled) return "paused";
  if (lastStatus === "failure") return "failing";
  if (lastStatus === "success") return "up";
  return "pending";
}

export function StatusBadge({ state }: { state: MonitorState }) {
  return <span className={`badge badge-${state}`}>{LABELS[state]}</span>;
}
