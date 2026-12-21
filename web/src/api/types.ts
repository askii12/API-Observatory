// Shapes of the API responses used by the dashboard; see
// docs/api/openapi.yaml for the full contract.

export interface Monitor {
  id: string;
  name: string;
  url: string;
  interval_seconds: number;
  timeout_ms: number;
  enabled: boolean;
  alerts_enabled: boolean;
  failure_threshold: number;
  recovery_threshold: number;
  // Warn this many days before the TLS certificate expires (ADR-0017); 0 is off.
  tls_expiry_days: number;
  // Response assertions (ADR-0019): expected codes, [] for any 2xx or 3xx,
  // and text the body must contain, or null.
  expected_status_codes: number[];
  body_contains: string | null;
  // Request method and headers (ADR-0021): header values are write-only,
  // so only names come back.
  method: RequestMethod;
  headers: { name: string }[];
  // Internal labels, sorted; and the public status page heading (ADR-0022).
  tags: string[];
  status_group: string | null;
  // Repeats the notification of an open down incident this often until it
  // is acknowledged; 0 is off (ADR-0023).
  reminder_minutes: number;
  // Availability objective in percent (ADR-0008); null for no SLO.
  slo_target: number | null;
  // Shown on the public status page (ADR-0013), as public_name when set.
  public: boolean;
  public_name: string | null;
  next_run_at: string;
  created_at: string;
  updated_at: string;
}

export interface ProbeResult {
  id: string;
  monitor_id: string;
  status: "success" | "failure";
  status_code?: number;
  latency_ms: number;
  error_message?: string;
  checked_at: string;
  // Where the check ran (ADR-0011).
  location: string;
  // Ran in a maintenance window (ADR-0016): left out of availability and the SLO.
  maintenance: boolean;
  // Earliest expiry in the TLS certificate chain (ADR-0017); absent for http.
  tls_expires_at?: string;
}

// A monitor's state in one active location (ADR-0011).
export interface LocationState {
  location: string;
  down: boolean;
  last_check: { status: "success" | "failure"; latency_ms: number; checked_at: string } | null;
}

// The rule that opened an incident (ADR-0004, ADR-0009, ADR-0010).
export type IncidentKind = "down" | "slo_burn_fast" | "slo_burn_slow" | "latency_anomaly" | "tls_expiry";

export interface Incident {
  id: string;
  monitor_id: string;
  kind: IncidentKind;
  opened_at: string;
  resolved_at: string | null;
  failure_count: number;
  last_error: string | null;
  // AI summary written on request (ADR-0012); plain text.
  summary: string | null;
  summary_model: string | null;
  summary_created_at: string | null;
  // Acknowledgement and reminders (ADR-0023).
  acknowledged_at: string | null;
  acknowledged_by: { key_id: string; name: string } | null;
  reminded_at: string | null;
  reminder_count: number;
}

export interface Page<T> {
  data: T[];
  limit: number;
  offset: number;
}

export interface LatencyMetrics {
  sample_count: number;
  average_ms: number;
  min_ms: number;
  max_ms: number;
  p50_ms: number;
  p95_ms: number;
  p99_ms: number;
}

export interface AvailabilityBucket {
  from: string;
  to: string;
  total_checks: number;
  success_checks: number;
  failed_checks: number;
  availability_rate: number | null;
}

export interface LatencyBucket extends LatencyMetrics {
  from: string;
  to: string;
}

export interface Analytics {
  metrics: {
    monitor_id: string;
    from: string;
    to: string;
    total_checks: number;
    success_checks: number;
    failed_checks: number;
    success_rate: number | null;
    latency: LatencyMetrics | null;
  };
  availability_timeline: AvailabilityBucket[];
  latency_timeline: LatencyBucket[];
  bucket: string;
}

export type Role = "admin" | "viewer";

// The body of POST and PUT /api/v1/monitors. The dashboard always sends
// every field, so a PUT never relies on server-side defaults.
export interface MonitorInput {
  name: string;
  url: string;
  interval_seconds: number;
  timeout_ms: number;
  enabled: boolean;
  alerts_enabled: boolean;
  failure_threshold: number;
  recovery_threshold: number;
  tls_expiry_days: number;
  expected_status_codes: number[];
  body_contains: string | null;
  method: RequestMethod;
  // An entry without a value keeps the stored value of that header.
  headers: HeaderInput[];
  tags: string[];
  status_group: string | null;
  reminder_minutes: number;
  slo_target: number | null;
  public: boolean;
  public_name: string | null;
}

export type RequestMethod = "GET" | "HEAD";

export interface HeaderInput {
  name: string;
  value?: string;
}

export function monitorInput(monitor: Monitor): MonitorInput {
  const {
    name,
    url,
    interval_seconds,
    timeout_ms,
    enabled,
    alerts_enabled,
    failure_threshold,
    recovery_threshold,
    tls_expiry_days,
    expected_status_codes,
    body_contains,
    method,
    headers,
    tags,
    status_group,
    reminder_minutes,
    slo_target,
    public: isPublic,
    public_name,
  } = monitor;
  return {
    name,
    url,
    interval_seconds,
    timeout_ms,
    enabled,
    alerts_enabled,
    failure_threshold,
    recovery_threshold,
    tls_expiry_days,
    expected_status_codes,
    body_contains,
    method,
    headers: headers.map(({ name }) => ({ name })),
    tags,
    status_group,
    reminder_minutes,
    slo_target,
    public: isPublic,
    public_name,
  };
}

export type ChannelType = "webhook" | "slack" | "email";

export interface NotificationChannel {
  id: string;
  name: string;
  type: ChannelType;
  // url is null for email channels, recipients for the others.
  url: string | null;
  recipients: string[] | null;
  // Routes incidents (ADR-0024): empty for every incident, otherwise those
  // of monitors with any of these tags.
  tags: string[];
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

// The body of POST and PUT /api/v1/notification-channels (ADR-0014). Each
// type sends only its own fields: webhook url and secret, slack url, email
// recipients. A webhook secret is write-only: required on create, omitted on
// update to keep the current one. The type cannot change on update.
export interface ChannelInput {
  type: ChannelType;
  name: string;
  enabled: boolean;
  url?: string;
  secret?: string;
  recipients?: string[];
  // Sent in full; [] routes every incident to the channel.
  tags?: string[];
}

export interface ChannelTestResult {
  delivered: boolean;
  status_code?: number;
  error?: string;
}

export interface SLOReport {
  monitor_id: string;
  target: number;
  window: string;
  window_start: string;
  window_end: string;
  data_from: string | null;
  total_checks: number;
  failed_checks: number;
  availability: number | null;
  error_budget: {
    allowed_failures: number;
    remaining_failures: number;
    remaining_ratio: number | null;
  };
  burn_rates: { period: string; total_checks: number; failed_checks: number; burn_rate: number | null }[];
}

// The public status page (ADR-0013): no IDs, URLs or error messages.
export interface StatusPage {
  status: "operational" | "partial_outage" | "major_outage";
  updated_at: string;
  monitors: StatusMonitor[];
  incidents: StatusIncident[];
  // Active and upcoming maintenance of public monitors (ADR-0016).
  maintenance: StatusMaintenance[];
}

export interface StatusMaintenance {
  title: string;
  starts_at: string;
  ends_at: string;
  monitors: string[];
}

export interface StatusMonitor {
  name: string;
  // The status page heading; monitors come ordered by it (ADR-0022).
  group: string | null;
  status: "operational" | "down" | "paused" | "maintenance";
  // 0 to 1 over the 90 days; null without checks.
  uptime: number | null;
  // 90 UTC days, oldest first.
  days: StatusDay[];
}

export interface StatusDay {
  date: string;
  checks: number;
  failures: number;
  availability: number | null;
}

export interface StatusIncident {
  monitor: string;
  opened_at: string;
  resolved_at: string | null;
}

// A maintenance window (ADR-0016): while active, no incident opens for its
// monitors and their checks are left out of availability and the SLO.
export type MaintenanceState = "upcoming" | "active" | "ended";

export interface MaintenanceWindow {
  id: string;
  title: string;
  starts_at: string;
  ends_at: string;
  monitor_ids: string[];
  state: MaintenanceState;
  created_at: string;
  updated_at: string;
}

export interface MaintenanceInput {
  title: string;
  starts_at: string;
  ends_at: string;
  monitor_ids: string[];
}

// Audit log (ADR-0020): who changed what, by field name, never values.
export type AuditTargetType = "monitor" | "notification_channel" | "maintenance_window" | "api_key";

export interface AuditEvent {
  id: string;
  occurred_at: string;
  actor: "api_key" | "cli";
  // The key that made the change and its name then; null for the CLI.
  actor_key_id: string | null;
  actor_key_name: string | null;
  // Such as "monitor.update".
  action: string;
  target_type: AuditTargetType;
  target_id: string;
  target_name: string;
  // Names of the fields an update changed; empty otherwise.
  fields: string[];
  request_id: string | null;
}

// API keys (ADR-0006). The key itself is returned once, on creation.
export interface APIKey {
  id: string;
  name: string;
  role: Role;
  // The first characters after "obs_", to tell keys apart.
  prefix: string;
  created_at: string;
  last_used_at: string | null;
}

export interface CreatedAPIKey extends APIKey {
  key: string;
}

// A tag in use and how many monitors have it (ADR-0022).
export interface TagCount {
  tag: string;
  monitors: number;
}
