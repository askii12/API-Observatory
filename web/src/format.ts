import type { IncidentKind } from "./api/types";

// Formatting helpers, with the user's locale and time zone.

export function formatDateTime(value: string): string {
  return new Date(value).toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  });
}

export function formatRelative(value: string, now: Date = new Date()): string {
  const seconds = Math.round((new Date(value).getTime() - now.getTime()) / 1000);
  const format = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
  const abs = Math.abs(seconds);
  if (abs < 60) return format.format(seconds, "second");
  if (abs < 3600) return format.format(Math.round(seconds / 60), "minute");
  if (abs < 86400) return format.format(Math.round(seconds / 3600), "hour");
  return format.format(Math.round(seconds / 86400), "day");
}

export function formatDuration(fromValue: string, toValue: string | null, now: Date = new Date()): string {
  const end = toValue ? new Date(toValue) : now;
  const minutes = Math.max(0, Math.round((end.getTime() - new Date(fromValue).getTime()) / 60_000));
  if (minutes < 60) return `${minutes} min`;
  const hours = Math.floor(minutes / 60);
  if (hours < 48) return `${hours} h ${minutes % 60} min`;
  return `${Math.floor(hours / 24)} d ${hours % 24} h`;
}

export function formatPercent(value: number | null): string {
  if (value === null) return "–";
  // 99.95 must not round up to a reassuring 100.
  return `${(Math.floor(value * 100) / 100).toFixed(2)}%`;
}

export function formatMs(value: number): string {
  return value >= 1000 ? `${(value / 1000).toFixed(2)} s` : `${Math.round(value)} ms`;
}

// byteLength is a string's length in UTF-8 bytes: the API limits names and
// secrets with Go's len(), so "ж" counts as 2.
export function byteLength(value: string): number {
  return new TextEncoder().encode(value).length;
}

const INCIDENT_KINDS: Record<IncidentKind, string> = {
  down: "Down",
  slo_burn_fast: "SLO burn, fast",
  slo_burn_slow: "SLO burn, slow",
  latency_anomaly: "Latency anomaly",
  tls_expiry: "TLS certificate expiry",
};

export function formatIncidentKind(kind: IncidentKind): string {
  return INCIDENT_KINDS[kind] ?? kind;
}
