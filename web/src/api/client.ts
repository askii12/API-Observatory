import type {
  APIKey,
  AuditEvent,
  AuditTargetType,
  Analytics,
  ChannelInput,
  ChannelTestResult,
  CreatedAPIKey,
  Incident,
  LocationState,
  MaintenanceInput,
  MaintenanceWindow,
  Monitor,
  MonitorInput,
  NotificationChannel,
  Page,
  ProbeResult,
  Role,
  SLOReport,
  StatusPage,
  TagCount,
} from "./types";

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
// Without a key it sends no Authorization header: only the public status
// page (ADR-0013) answers that.
export class ApiClient {
  private readonly key: string | null;
  private readonly fetchFn: typeof fetch;

  constructor(key: string | null, fetchFn: typeof fetch = fetch.bind(globalThis)) {
    this.key = key;
    this.fetchFn = fetchFn;
  }

  private get<T>(path: string, signal?: AbortSignal): Promise<T> {
    return this.request<T>("GET", path, undefined, signal);
  }

  private async request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    let response: Response;
    try {
      response = await this.fetchFn(path, {
        method,
        // The key goes only in this header, never in a URL.
        headers: {
          ...(this.key === null ? {} : { Authorization: `Bearer ${this.key}` }),
          Accept: "application/json",
          ...(body === undefined ? {} : { "Content-Type": "application/json" }),
        },
        body: body === undefined ? undefined : JSON.stringify(body),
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
    if (response.status === 204) return undefined as T;
    return (await response.json()) as T;
  }

  // role finds what the key may do with an admin-only endpoint: listing
  // API keys succeeds for admin keys and is refused (403) for viewers.
  async role(signal?: AbortSignal): Promise<Role> {
    try {
      await this.get<unknown>("/api/v1/api-keys", signal);
      return "admin";
    } catch (error) {
      if (error instanceof ApiError && error.status === 403) return "viewer";
      throw error;
    }
  }

  // The public status page (ADR-0013); needs no key.
  statusPage(signal?: AbortSignal) {
    return this.get<StatusPage>("/api/v1/status", signal);
  }

  createMonitor(input: MonitorInput) {
    return this.request<Monitor>("POST", "/api/v1/monitors", input);
  }

  updateMonitor(id: string, input: MonitorInput) {
    return this.request<Monitor>("PUT", `/api/v1/monitors/${encodeURIComponent(id)}`, input);
  }

  deleteMonitor(id: string) {
    return this.request<void>("DELETE", `/api/v1/monitors/${encodeURIComponent(id)}`);
  }

  listMonitorLocations(id: string, signal?: AbortSignal) {
    return this.get<{ data: LocationState[] }>(`/api/v1/monitors/${encodeURIComponent(id)}/locations`, signal);
  }

  getSLO(id: string, signal?: AbortSignal) {
    return this.get<SLOReport>(`/api/v1/monitors/${encodeURIComponent(id)}/slo`, signal);
  }

  listChannels(signal?: AbortSignal) {
    return this.get<NotificationChannel[]>("/api/v1/notification-channels", signal);
  }

  getChannel(id: string, signal?: AbortSignal) {
    return this.get<NotificationChannel>(`/api/v1/notification-channels/${encodeURIComponent(id)}`, signal);
  }

  createChannel(input: ChannelInput) {
    return this.request<NotificationChannel>("POST", "/api/v1/notification-channels", input);
  }

  updateChannel(id: string, input: ChannelInput) {
    return this.request<NotificationChannel>("PUT", `/api/v1/notification-channels/${encodeURIComponent(id)}`, input);
  }

  deleteChannel(id: string) {
    return this.request<void>("DELETE", `/api/v1/notification-channels/${encodeURIComponent(id)}`);
  }

  // API keys (ADR-0006), admin only. The created key is returned once.
  listAPIKeys(signal?: AbortSignal) {
    return this.get<APIKey[]>("/api/v1/api-keys", signal);
  }

  createAPIKey(input: { name: string; role: Role }) {
    return this.request<CreatedAPIKey>("POST", "/api/v1/api-keys", input);
  }

  deleteAPIKey(id: string) {
    return this.request<void>("DELETE", `/api/v1/api-keys/${encodeURIComponent(id)}`);
  }

  // The audit log (ADR-0020), admin only.
  listAuditEvents(query: { targetType?: AuditTargetType; limit: number; offset: number }, signal?: AbortSignal) {
    const params = new URLSearchParams({ limit: String(query.limit), offset: String(query.offset) });
    if (query.targetType) params.set("target_type", query.targetType);
    return this.get<Page<AuditEvent>>(`/api/v1/audit-events?${params}`, signal);
  }

  // Maintenance windows (ADR-0016): reads for viewers, changes for admins.
  listMaintenance(query: { state?: "active" | "upcoming" | "past"; monitorId?: string; limit?: number }, signal?: AbortSignal) {
    const params = new URLSearchParams({ limit: String(query.limit ?? 100) });
    if (query.state) params.set("state", query.state);
    if (query.monitorId) params.set("monitor_id", query.monitorId);
    return this.get<Page<MaintenanceWindow>>(`/api/v1/maintenance-windows?${params}`, signal);
  }

  getMaintenance(id: string, signal?: AbortSignal) {
    return this.get<MaintenanceWindow>(`/api/v1/maintenance-windows/${encodeURIComponent(id)}`, signal);
  }

  createMaintenance(input: MaintenanceInput) {
    return this.request<MaintenanceWindow>("POST", "/api/v1/maintenance-windows", input);
  }

  updateMaintenance(id: string, input: MaintenanceInput) {
    return this.request<MaintenanceWindow>("PUT", `/api/v1/maintenance-windows/${encodeURIComponent(id)}`, input);
  }

  deleteMaintenance(id: string) {
    return this.request<void>("DELETE", `/api/v1/maintenance-windows/${encodeURIComponent(id)}`);
  }

  // Records who took an open incident, stopping its reminders (ADR-0023).
  acknowledgeIncident(id: string) {
    return this.request<Incident>("POST", `/api/v1/incidents/${encodeURIComponent(id)}/acknowledge`);
  }

  // Writes the incident's AI summary (ADR-0012): billed, admin only.
  summarizeIncident(id: string) {
    return this.request<Incident>("POST", `/api/v1/incidents/${encodeURIComponent(id)}/summary`);
  }

  testChannel(id: string) {
    return this.request<ChannelTestResult>("POST", `/api/v1/notification-channels/${encodeURIComponent(id)}/test`);
  }

  // With tags, only the monitors that have every one of them (ADR-0022).
  listMonitors(signal?: AbortSignal, tags: readonly string[] = []) {
    const query = new URLSearchParams(tags.map((tag) => ["tag", tag]));
    return this.get<Monitor[]>(`/api/v1/monitors${tags.length > 0 ? `?${query}` : ""}`, signal);
  }

  listMonitorTags(signal?: AbortSignal) {
    return this.get<TagCount[]>("/api/v1/monitor-tags", signal);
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

  listOpenMonitorIncidents(id: string, signal?: AbortSignal) {
    return this.get<Page<Incident>>(`/api/v1/monitors/${encodeURIComponent(id)}/incidents?status=open&limit=100`, signal);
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
