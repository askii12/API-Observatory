import type { Analytics, Incident, Monitor, Page, ProbeResult } from "./types";

// ApiError carries the HTTP status, so callers can tell a revoked key (401)
// from a missing permission (403) or a missing resource (404).
export class ApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

// The API is served from the same origin (nginx or the Vite proxy), so
// paths are relative and no CORS is involved (ADR-0007).
export class ApiClient {
  private readonly key: string;
  private readonly fetchFn: typeof fetch;

  constructor(key: string, fetchFn: typeof fetch = fetch.bind(globalThis)) {
    this.key = key;
    this.fetchFn = fetchFn;
  }

  private async get<T>(path: string, signal?: AbortSignal): Promise<T> {
    let response: Response;
    try {
      response = await this.fetchFn(path, {
        // The key goes only in this header, never in a URL.
        headers: { Authorization: `Bearer ${this.key}`, Accept: "application/json" },
        signal,
      });
    } catch (error) {
      if (error instanceof DOMException && error.name === "AbortError") throw error;
      throw new ApiError(0, "The API cannot be reached.");
    }

    if (!response.ok) {
      let message = `Request failed with status ${response.status}.`;
      try {
        const body = (await response.json()) as { error?: unknown };
        if (typeof body.error === "string") message = body.error;
      } catch {
        // Not JSON (e.g. a proxy error page); keep the generic message.
      }
      throw new ApiError(response.status, message);
    }
    return (await response.json()) as T;
  }

  listMonitors(signal?: AbortSignal) {
    return this.get<Monitor[]>("/api/v1/monitors", signal);
  }

  getMonitor(id: string, signal?: AbortSignal) {
    return this.get<Monitor>(`/api/v1/monitors/${encodeURIComponent(id)}`, signal);
  }

  listResults(id: string, limit: number, signal?: AbortSignal) {
    return this.get<Page<ProbeResult>>(
      `/api/v1/monitors/${encodeURIComponent(id)}/results?limit=${limit}`,
      signal,
    );
  }

  listMonitorIncidents(id: string, limit: number, signal?: AbortSignal) {
    return this.get<Page<Incident>>(
      `/api/v1/monitors/${encodeURIComponent(id)}/incidents?limit=${limit}`,
      signal,
    );
  }

  listOpenIncidents(signal?: AbortSignal) {
    return this.get<Page<Incident>>("/api/v1/incidents?status=open&limit=100", signal);
  }

  getAnalytics(id: string, range: AnalyticsRange, signal?: AbortSignal) {
    const to = new Date();
    const from = new Date(to.getTime() - RANGES[range].durationMs);
    const query = new URLSearchParams({
      from: from.toISOString(),
      to: to.toISOString(),
      bucket: RANGES[range].bucket,
    });
    return this.get<Analytics>(
      `/api/v1/monitors/${encodeURIComponent(id)}/analytics?${query}`,
      signal,
    );
  }
}

export type AnalyticsRange = "24h" | "7d";

// 96 and 168 buckets: enough detail, small responses.
export const RANGES: Record<AnalyticsRange, { durationMs: number; bucket: string }> = {
  "24h": { durationMs: 24 * 3600_000, bucket: "15m" },
  "7d": { durationMs: 7 * 24 * 3600_000, bucket: "1h" },
};
