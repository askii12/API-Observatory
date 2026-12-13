package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestSummaryInputAndSave(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	incidents := NewIncidentRepository(db)
	ctx := context.Background()
	monitor := createAlertingMonitor(t, repo, true, 2, 1)
	opened := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	resolved := opened.Add(10 * time.Minute)

	var incidentID string
	if err := db.QueryRow(`
		INSERT INTO incidents (monitor_id, opened_at, resolved_at, failure_count, last_error)
		VALUES ($1, $2, $3, 2, 'connection refused') RETURNING id`, monitor.ID, opened, resolved).Scan(&incidentID); err != nil {
		t.Fatal(err)
	}

	insert := func(at time.Time, location string, status domain.ProbeStatus, code any, latency int, msg any) {
		t.Helper()
		if _, err := db.Exec(`
			INSERT INTO probe_results (monitor_id, status, status_code, latency_ms, error_message, checked_at, location)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, monitor.ID, string(status), code, latency, msg, at, location); err != nil {
			t.Fatal(err)
		}
	}
	// Before: two healthy checks; 40 minutes before is outside the lead time.
	insert(opened.Add(-20*time.Minute), "eu-west", domain.ProbeStatusSuccess, 200, 100, nil)
	insert(opened.Add(-10*time.Minute), "us-east", domain.ProbeStatusSuccess, 200, 140, nil)
	insert(opened.Add(-40*time.Minute), "eu-west", domain.ProbeStatusFailure, 500, 10, "old")
	// During: failures in eu-west, a 503 in us-east, recovery at resolved_at.
	insert(opened, "eu-west", domain.ProbeStatusFailure, nil, 5000, "connection refused")
	insert(opened.Add(time.Minute), "eu-west", domain.ProbeStatusFailure, nil, 5000, "connection refused")
	insert(opened.Add(2*time.Minute), "us-east", domain.ProbeStatusFailure, 503, 80, "unexpected status 503")
	insert(resolved, "eu-west", domain.ProbeStatusSuccess, 200, 300, nil)
	insert(resolved.Add(time.Minute), "eu-west", domain.ProbeStatusFailure, nil, 1, "after")

	input, err := incidents.SummaryInput(ctx, incidentID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if input.MonitorName != monitor.Name || input.FailureThreshold != 2 || input.Incident.LastError == nil {
		t.Errorf("input = %+v", input)
	}
	before, during := input.Before, input.During
	if len(before.Locations) != 2 || before.Locations[0].Successes != 1 || before.Locations[0].Failures != 0 || *before.P50Ms != 120 || before.FirstFailure != nil {
		t.Errorf("before = %+v", before)
	}
	if len(during.Locations) != 2 || during.Locations[0] != (domain.LocationCounts{Location: "eu-west", Successes: 1, Failures: 2}) {
		t.Errorf("during locations = %+v", during.Locations)
	}
	if during.StatusCodes[0] != 2 || during.StatusCodes[503] != 1 || during.StatusCodes[200] != 1 {
		t.Errorf("status codes = %v", during.StatusCodes)
	}
	if len(during.Errors) != 2 || during.Errors[0] != (domain.ErrorCount{Message: "connection refused", Count: 2}) {
		t.Errorf("errors = %+v", during.Errors)
	}
	if !during.FirstFailure.Equal(opened) || !during.LastFailure.Equal(opened.Add(2*time.Minute)) || !during.To.Equal(resolved) {
		t.Errorf("failures %v..%v, to %v", during.FirstFailure, during.LastFailure, during.To)
	}

	at := time.Now().UTC().Truncate(time.Second)
	saved, err := incidents.SaveSummary(ctx, incidentID, domain.IncidentSummary{Text: "eu-west refused connections for 10 minutes.", Model: "claude-opus-5-5"}, at)
	if err != nil || *saved.Summary != "eu-west refused connections for 10 minutes." || *saved.SummaryModel != "claude-opus-5-5" || !saved.SummaryCreatedAt.Equal(at) {
		t.Fatalf("saved = %+v, %v", saved, err)
	}
	listed, err := incidents.List(ctx, domain.IncidentFilter{MonitorID: monitor.ID, Limit: 10})
	if err != nil || len(listed) != 1 || listed[0].Summary == nil {
		t.Errorf("listed = %+v, %v", listed, err)
	}

	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "nope"} {
		if _, err := incidents.SummaryInput(ctx, id, time.Now()); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("SummaryInput(%s) = %v", id, err)
		}
		if _, err := incidents.SaveSummary(ctx, id, domain.IncidentSummary{Text: "x"}, at); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("SaveSummary(%s) = %v", id, err)
		}
	}
}
