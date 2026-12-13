package postgres

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func createAlertingMonitor(t *testing.T, repo *MonitorRepository, alerts bool, failures, recoveries int) *domain.Monitor {
	t.Helper()

	monitor := &domain.Monitor{
		Name:              "Alerting test",
		URL:               "https://example.com",
		IntervalSeconds:   60,
		TimeoutMs:         5000,
		Enabled:           true,
		AlertsEnabled:     alerts,
		FailureThreshold:  failures,
		RecoveryThreshold: recoveries,
	}
	if err := repo.Create(context.Background(), monitor); err != nil {
		t.Fatalf("create monitor: %v", err)
	}
	return monitor
}

func probeResult(monitorID string, status domain.ProbeStatus, checkedAt time.Time, errorMessage string) domain.ProbeResult {
	result := domain.ProbeResult{MonitorID: monitorID, Status: status, LatencyMs: 10, CheckedAt: checkedAt}
	if errorMessage != "" {
		result.ErrorMessage = &errorMessage
	}
	return result
}

type monitorAlertState struct {
	failures, successes int
	results             int
}

func readAlertState(t *testing.T, db *sql.DB, monitorID string) monitorAlertState {
	t.Helper()

	var state monitorAlertState
	err := db.QueryRow(`
		SELECT
			COALESCE((SELECT consecutive_failures FROM monitor_locations WHERE monitor_id = $1 AND location = 'default'), 0),
			COALESCE((SELECT consecutive_successes FROM monitor_locations WHERE monitor_id = $1 AND location = 'default'), 0),
			(SELECT COUNT(*) FROM probe_results WHERE monitor_id = $1)
	`, monitorID).Scan(&state.failures, &state.successes, &state.results)
	if err != nil {
		t.Fatalf("read alert state: %v", err)
	}
	return state
}

type incidentRow struct {
	id           string
	openedAt     time.Time
	resolvedAt   sql.NullTime
	failureCount int
	lastError    sql.NullString
}

func readIncidents(t *testing.T, db *sql.DB, monitorID string) []incidentRow {
	t.Helper()

	rows, err := db.Query(`
		SELECT id, opened_at, resolved_at, failure_count, last_error
		FROM incidents WHERE monitor_id = $1 ORDER BY opened_at
	`, monitorID)
	if err != nil {
		t.Fatalf("read incidents: %v", err)
	}
	defer rows.Close()

	var incidents []incidentRow
	for rows.Next() {
		var row incidentRow
		if err := rows.Scan(&row.id, &row.openedAt, &row.resolvedAt, &row.failureCount, &row.lastError); err != nil {
			t.Fatalf("scan incident: %v", err)
		}
		incidents = append(incidents, row)
	}
	return incidents
}

func TestRecordIncidentLifecycle(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewProbeResultRepository(db)
	ctx := context.Background()

	monitor := createAlertingMonitor(t, monitorRepo, true, 3, 2)
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	at := func(minute int) time.Time { return start.Add(time.Duration(minute) * time.Minute) }

	steps := []struct {
		status    domain.ProbeStatus
		err       string
		want      domain.IncidentTransition
		failures  int
		successes int
	}{
		{status: domain.ProbeStatusFailure, err: "timeout", failures: 1},
		{status: domain.ProbeStatusFailure, err: "timeout", failures: 2},
		{status: domain.ProbeStatusFailure, err: "status 503", want: domain.IncidentOpened, failures: 3},
		{status: domain.ProbeStatusFailure, err: "status 502", failures: 4},
		{status: domain.ProbeStatusSuccess, successes: 1},
		{status: domain.ProbeStatusSuccess, want: domain.IncidentResolved, successes: 2},
		{status: domain.ProbeStatusSuccess, successes: 3},
	}

	var openedID string
	for i, step := range steps {
		change, err := repo.Record(ctx, probeResult(monitor.ID, step.status, at(i), step.err))
		if err != nil {
			t.Fatalf("step %d: Record() error = %v", i, err)
		}
		if change.Transition != step.want {
			t.Errorf("step %d: transition = %q, want %q", i, change.Transition, step.want)
		}
		if step.want != domain.IncidentUnchanged && change.IncidentID == "" {
			t.Errorf("step %d: no incident ID", i)
		}
		if step.want == domain.IncidentOpened {
			openedID = change.IncidentID
		}
		if step.want == domain.IncidentResolved && change.IncidentID != openedID {
			t.Errorf("resolved incident %s, want the opened %s", change.IncidentID, openedID)
		}

		state := readAlertState(t, db, monitor.ID)
		if state.failures != step.failures || state.successes != step.successes || state.results != i+1 {
			t.Errorf("step %d: state = %+v, want failures %d, successes %d, results %d",
				i, state, step.failures, step.successes, i+1)
		}
	}

	incidents := readIncidents(t, db, monitor.ID)
	if len(incidents) != 1 {
		t.Fatalf("incidents = %d, want 1", len(incidents))
	}
	incident := incidents[0]
	if !incident.openedAt.Equal(at(2)) {
		t.Errorf("opened_at = %v, want the third probe's time %v", incident.openedAt, at(2))
	}
	if !incident.resolvedAt.Valid || !incident.resolvedAt.Time.Equal(at(5)) {
		t.Errorf("resolved_at = %v, want %v", incident.resolvedAt, at(5))
	}
	if incident.failureCount != 3 {
		t.Errorf("failure_count = %d, want 3", incident.failureCount)
	}
	if incident.lastError.String != "status 502" {
		t.Errorf("last_error = %q, want the latest failure's error", incident.lastError.String)
	}
}

func TestRecordWithAlertsDisabledOpensNoIncident(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewProbeResultRepository(db)

	monitor := createAlertingMonitor(t, monitorRepo, false, 1, 1)

	for i := range 5 {
		change, err := repo.Record(context.Background(), probeResult(monitor.ID, domain.ProbeStatusFailure, time.Now(), "down"))
		if err != nil {
			t.Fatalf("Record() error = %v", err)
		}
		if change.Transition != domain.IncidentUnchanged {
			t.Fatalf("probe %d: transition = %q, want none", i, change.Transition)
		}
	}

	if incidents := readIncidents(t, db, monitor.ID); len(incidents) != 0 {
		t.Errorf("incidents = %d, want none", len(incidents))
	}
	if state := readAlertState(t, db, monitor.ID); state.failures != 5 {
		t.Errorf("consecutive_failures = %d, want 5 (counted even with alerts off)", state.failures)
	}
}

func TestRecordDeletedMonitorIsNotFound(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewProbeResultRepository(db)
	ctx := context.Background()

	monitor := createAlertingMonitor(t, monitorRepo, true, 3, 1)
	if err := monitorRepo.Delete(ctx, monitor.ID); err != nil {
		t.Fatalf("delete monitor: %v", err)
	}

	_, err := repo.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusFailure, time.Now(), "down"))
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Record() error = %v, want ErrNotFound", err)
	}

	var results int
	if err := db.QueryRow(`SELECT COUNT(*) FROM probe_results WHERE monitor_id = $1`, monitor.ID).Scan(&results); err != nil {
		t.Fatalf("count results: %v", err)
	}
	if results != 0 {
		t.Errorf("results = %d, want none", results)
	}
}

// Concurrent results for one monitor (overlapping leases) are applied one
// at a time: every failure is counted and exactly one incident opens.
func TestRecordConcurrentResultsOpenOneIncident(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewProbeResultRepository(db)

	monitor := createAlertingMonitor(t, monitorRepo, true, 3, 1)

	const writers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	opened := 0
	errs := make(chan error, writers)

	for range writers {
		wg.Go(func() {
			change, err := repo.Record(context.Background(), probeResult(monitor.ID, domain.ProbeStatusFailure, time.Now(), "down"))
			if err != nil {
				errs <- err
				return
			}
			if change.Transition == domain.IncidentOpened {
				mu.Lock()
				opened++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("Record() error = %v", err)
	}
	if opened != 1 {
		t.Errorf("incidents opened = %d, want exactly 1", opened)
	}
	if incidents := readIncidents(t, db, monitor.ID); len(incidents) != 1 {
		t.Errorf("incident rows = %d, want 1", len(incidents))
	}
	if state := readAlertState(t, db, monitor.ID); state.failures != writers || state.results != writers {
		t.Errorf("state = %+v, want %d failures and results", state, writers)
	}
}

// The database rejects a second open incident even if the application
// logic were bypassed.
func TestIncidentsAllowOneOpenPerMonitor(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	monitor := createAlertingMonitor(t, monitorRepo, true, 3, 1)

	insert := `INSERT INTO incidents (monitor_id, opened_at, failure_count) VALUES ($1, NOW(), 3)`
	if _, err := db.Exec(insert, monitor.ID); err != nil {
		t.Fatalf("first open incident: %v", err)
	}
	if _, err := db.Exec(insert, monitor.ID); err == nil {
		t.Fatal("second open incident was accepted, want a unique violation")
	}

	// Once resolved, a new one may open.
	if _, err := db.Exec(`UPDATE incidents SET resolved_at = NOW() WHERE monitor_id = $1`, monitor.ID); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, err := db.Exec(insert, monitor.ID); err != nil {
		t.Errorf("new incident after resolution: %v", err)
	}
}
