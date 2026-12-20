package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/askii12/api-observatory/internal/domain"
)

type MonitorRepository struct {
	db *sql.DB
}

func NewMonitorRepository(db *sql.DB) *MonitorRepository {
	return &MonitorRepository{db: db}
}

// activeLocationSQL is true for a worker_locations row wl of an active
// location (ADR-0011).
var activeLocationSQL = fmt.Sprintf("wl.last_seen_at > NOW() - INTERVAL '%d seconds'", int(domain.LocationActiveWindow.Seconds()))

// nextRunAtSQL is a monitor m's next check: the earliest of its active
// locations, else of any location, else its creation (no worker has seen it
// yet, so it is due).
var nextRunAtSQL = `COALESCE((
		SELECT COALESCE(MIN(ml.next_run_at) FILTER (WHERE ` + activeLocationSQL + `), MIN(ml.next_run_at))
		FROM monitor_locations AS ml
		LEFT JOIN worker_locations AS wl ON wl.location = ml.location
		WHERE ml.monitor_id = m.id
	), m.created_at)`

// monitorColumns lists the columns scanMonitor reads, in its order, for a
// monitors row aliased m.
var monitorColumns = `
	m.id, m.name, m.url, m.interval_seconds, m.timeout_ms, m.enabled,
	m.alerts_enabled, m.failure_threshold, m.recovery_threshold,
	` + nextRunAtSQL + `, m.created_at, m.updated_at, m.slo_target, m.public, m.public_name, m.tls_expiry_days,
	array_to_json(m.expected_status_codes)::text, m.body_contains, m.method, m.headers::text,
	array_to_json(m.tags)::text, m.status_group, m.reminder_minutes`

// rowScanner is satisfied by *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanMonitor(row rowScanner, monitor *domain.Monitor) error {
	var sloTarget sql.NullFloat64
	var statusCodes, headers, tags string
	err := row.Scan(
		&monitor.ID,
		&monitor.Name,
		&monitor.URL,
		&monitor.IntervalSeconds,
		&monitor.TimeoutMs,
		&monitor.Enabled,
		&monitor.AlertsEnabled,
		&monitor.FailureThreshold,
		&monitor.RecoveryThreshold,
		&monitor.NextRunAt,
		&monitor.CreatedAt,
		&monitor.UpdatedAt,
		&sloTarget,
		&monitor.Public,
		nullStringDest{&monitor.PublicName},
		&monitor.TLSExpiryDays,
		&statusCodes,
		nullStringDest{&monitor.BodyContains},
		&monitor.Method,
		&headers,
		&tags,
		nullStringDest{&monitor.StatusGroup},
		&monitor.ReminderMinutes,
	)
	monitor.SLOTarget = nil
	if err == nil && sloTarget.Valid {
		monitor.SLOTarget = &sloTarget.Float64
	}
	if err != nil {
		return err
	}
	monitor.ExpectedStatusCodes = []int{}
	if err := json.Unmarshal([]byte(statusCodes), &monitor.ExpectedStatusCodes); err != nil {
		return fmt.Errorf("decode expected status codes: %w", err)
	}
	if monitor.Headers, err = decodeHeaders(headers); err != nil {
		return err
	}
	monitor.Tags = []string{}
	if err := json.Unmarshal([]byte(tags), &monitor.Tags); err != nil {
		return fmt.Errorf("decode tags: %w", err)
	}
	return nil
}

// Create inserts a monitor. Its NextRunAt is its creation time: it is due as
// soon as each location's workers see it, within one poll (ADR-0011).
func (r *MonitorRepository) Create(
	ctx context.Context,
	monitor *domain.Monitor,
) error {
	query := `
		INSERT INTO monitors (
			name, url, interval_seconds, timeout_ms, enabled,
			alerts_enabled, failure_threshold, recovery_threshold, slo_target,
			public, public_name, tls_expiry_days, expected_status_codes, body_contains,
			method, headers, tags, status_group, reminder_minutes
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		RETURNING
			id, created_at, created_at, updated_at
	`

	return r.db.QueryRowContext(
		ctx,
		query,
		monitor.Name,
		monitor.URL,
		monitor.IntervalSeconds,
		monitor.TimeoutMs,
		monitor.Enabled,
		monitor.AlertsEnabled,
		monitor.FailureThreshold,
		monitor.RecoveryThreshold,
		monitor.SLOTarget,
		monitor.Public,
		monitor.PublicName,
		monitor.TLSExpiryDays,
		statusCodesArg(monitor.ExpectedStatusCodes),
		monitor.BodyContains,
		methodArg(monitor.Method),
		headersArg(monitor.Headers),
		tagsArg(monitor.Tags),
		monitor.StatusGroup,
		monitor.ReminderMinutes,
	).Scan(
		&monitor.ID,
		&monitor.NextRunAt,
		&monitor.CreatedAt,
		&monitor.UpdatedAt,
	)
}

// List returns monitors newest first; with tags, those that have all of
// them, found through the GIN index (ADR-0022).
func (r *MonitorRepository) List(
	ctx context.Context,
	tags []string,
) ([]domain.Monitor, error) {
	query := `SELECT ` + monitorColumns + `
		FROM monitors AS m
		WHERE m.tags @> $1::text[]
		ORDER BY m.created_at DESC
	`

	rows, err := r.db.QueryContext(ctx, query, tagsArg(tags))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	monitors := make([]domain.Monitor, 0)

	for rows.Next() {
		var monitor domain.Monitor

		if err := scanMonitor(rows, &monitor); err != nil {
			return nil, err
		}

		monitors = append(monitors, monitor)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return monitors, nil
}

func (r *MonitorRepository) GetByID(
	ctx context.Context,
	id string,
) (*domain.Monitor, error) {
	query := `SELECT ` + monitorColumns + `
		FROM monitors AS m
		WHERE m.id = $1
	`

	var monitor domain.Monitor

	err := scanMonitor(r.db.QueryRowContext(ctx, query, id), &monitor)

	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return nil, fmt.Errorf("monitor %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}

	return &monitor, nil
}

// Update replaces the monitor's editable fields. It does not touch the
// schedules or the alert counters (monitor_locations): a changed threshold applies from the next
// probe on, to the streak so far.
func (r *MonitorRepository) Update(
	ctx context.Context,
	monitor *domain.Monitor,
) error {
	query := `
		UPDATE monitors AS m
		SET
			name = $1,
			url = $2,
			interval_seconds = $3,
			timeout_ms = $4,
			enabled = $5,
			alerts_enabled = $6,
			failure_threshold = $7,
			recovery_threshold = $8,
			slo_target = $9,
			public = $10,
			public_name = $11,
			tls_expiry_days = $12,
			expected_status_codes = $13,
			body_contains = $14,
			method = $15,
			headers = $16,
			tags = $17,
			status_group = $18,
			reminder_minutes = $19,
			updated_at = NOW()
		WHERE id = $20
		RETURNING ` + monitorColumns

	err := scanMonitor(r.db.QueryRowContext(
		ctx,
		query,
		monitor.Name,
		monitor.URL,
		monitor.IntervalSeconds,
		monitor.TimeoutMs,
		monitor.Enabled,
		monitor.AlertsEnabled,
		monitor.FailureThreshold,
		monitor.RecoveryThreshold,
		monitor.SLOTarget,
		monitor.Public,
		monitor.PublicName,
		monitor.TLSExpiryDays,
		statusCodesArg(monitor.ExpectedStatusCodes),
		monitor.BodyContains,
		methodArg(monitor.Method),
		headersArg(monitor.Headers),
		tagsArg(monitor.Tags),
		monitor.StatusGroup,
		monitor.ReminderMinutes,
		monitor.ID,
	), monitor)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return fmt.Errorf("monitor %s: %w", monitor.ID, domain.ErrNotFound)
	}

	return err
}

func (r *MonitorRepository) Delete(
	ctx context.Context,
	id string,
) error {
	query := `DELETE FROM monitors WHERE id = $1`

	result, err := r.db.ExecContext(ctx, query, id)
	if isInvalidID(err) {
		return fmt.Errorf("monitor %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if affected == 0 {
		return fmt.Errorf("monitor %s: %w", id, domain.ErrNotFound)
	}

	return nil
}

// statusCodesArg passes expected status codes as an INTEGER[]: never NULL,
// which the column rejects.
func statusCodesArg(codes []int) []int32 {
	out := make([]int32, len(codes))
	for i, c := range codes {
		out[i] = int32(c)
	}
	return out
}

// tagsArg passes tags as a TEXT[]: never NULL, which the column rejects.
func tagsArg(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}

// storedHeader is how request headers are stored (ADR-0021): unlike
// domain.RequestHeader, it serializes the value.
type storedHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// headersArg passes request headers as JSONB: never NULL.
func headersArg(headers []domain.RequestHeader) string {
	stored := make([]storedHeader, len(headers))
	for i, h := range headers {
		stored[i] = storedHeader(h)
	}
	data, _ := json.Marshal(stored) // strings only: cannot fail
	return string(data)
}

func decodeHeaders(data string) ([]domain.RequestHeader, error) {
	var stored []storedHeader
	if err := json.Unmarshal([]byte(data), &stored); err != nil {
		return nil, fmt.Errorf("decode request headers: %w", err)
	}
	headers := make([]domain.RequestHeader, len(stored))
	for i, h := range stored {
		headers[i] = domain.RequestHeader(h)
	}
	return headers, nil
}

// methodArg defaults an unset method to GET.
func methodArg(method string) string {
	if method == "" {
		return domain.MethodGet
	}
	return method
}

// ListTags returns the tags in use with how many monitors have each, by
// tag (ADR-0022).
func (r *MonitorRepository) ListTags(ctx context.Context) ([]domain.TagCount, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT tag, COUNT(*)
		FROM monitors AS m, unnest(m.tags) AS tag
		GROUP BY tag
		ORDER BY tag
	`)
	if err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	defer rows.Close()

	tags := make([]domain.TagCount, 0)
	for rows.Next() {
		var t domain.TagCount
		if err := rows.Scan(&t.Tag, &t.Monitors); err != nil {
			return nil, fmt.Errorf("scan tag: %w", err)
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}
