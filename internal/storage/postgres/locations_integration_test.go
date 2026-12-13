package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func locationScheduler(t *testing.T, db *sql.DB, location string) *MonitorScheduler {
	t.Helper()
	s, err := NewMonitorScheduler(db, location)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestNewMonitorSchedulerRejectsInvalidLocation(t *testing.T) {
	if _, err := NewMonitorScheduler(nil, "EU West"); err == nil {
		t.Error("accepted location \"EU West\"")
	}
}

func TestEveryLocationChecksEveryMonitor(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	ctx := context.Background()
	monitor := createClaimTestMonitor(t, repo, "Everywhere", true)
	eu, us := locationScheduler(t, db, "eu-west"), locationScheduler(t, db, "us-east")

	// Each location claims the monitor once; a second worker of the same
	// location finds it leased.
	for _, s := range []*MonitorScheduler{eu, us} {
		claimed, err := s.ClaimDue(ctx, "w-"+s.location, 10, time.Minute)
		if err != nil || len(claimed) != 1 || claimed[0].ID != monitor.ID {
			t.Fatalf("%s claimed %+v, %v", s.location, claimed, err)
		}
	}
	if again, err := eu.ClaimDue(ctx, "w-eu-2", 10, time.Minute); err != nil || len(again) != 0 {
		t.Fatalf("second eu-west worker claimed %+v, %v", again, err)
	}

	// Completing in one location leaves the other's lease and schedule alone.
	if err := eu.Complete(ctx, monitor.ID, "w-eu-west"); err != nil {
		t.Fatal(err)
	}
	if err := us.Complete(ctx, monitor.ID, "w-eu-west"); err == nil {
		t.Error("us-east completed with eu-west's worker")
	}
	if err := us.Release(ctx, monitor.ID, "w-us-east", 10*time.Second); err != nil {
		t.Fatal(err)
	}

	// The API's next_run_at is the earliest of the active locations: us-east
	// retries in 10 s, eu-west checks again in 60 s.
	got, err := repo.GetByID(ctx, monitor.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ahead := time.Until(got.NextRunAt); ahead < 5*time.Second || ahead > 15*time.Second {
		t.Errorf("next_run_at in %s, want about 10 s (us-east)", ahead)
	}

	// Once us-east is inactive, eu-west's schedule counts.
	if _, err := db.Exec(`UPDATE worker_locations SET last_seen_at = NOW() - INTERVAL '5 minutes' WHERE location = 'us-east'`); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.GetByID(ctx, monitor.ID)
	if ahead := time.Until(got.NextRunAt); ahead < 50*time.Second {
		t.Errorf("next_run_at in %s, want about 60 s (eu-west)", ahead)
	}

	// A monitor created later is picked up by the next poll of each location.
	later := createClaimTestMonitor(t, repo, "Later", true)
	claimed, err := us.ClaimDue(ctx, "w-us-east", 10, time.Minute)
	if err != nil || len(claimed) != 1 || claimed[0].ID != later.ID {
		t.Errorf("us-east claimed %+v, %v; want the new monitor", claimed, err)
	}
}

func recordAt(t *testing.T, results *ProbeResultRepository, monitorID, location string, status domain.ProbeStatus, at time.Time) domain.IncidentChange {
	t.Helper()
	result := domain.ProbeResult{MonitorID: monitorID, Status: status, LatencyMs: 100, CheckedAt: at, Location: location}
	if status == domain.ProbeStatusFailure {
		msg := "connection refused"
		result.ErrorMessage = &msg
	}
	change, err := results.Record(context.Background(), result)
	if err != nil {
		t.Fatal(err)
	}
	return change
}

func TestDownIncidentNeedsMajorityOfLocations(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	results := NewProbeResultRepository(db)
	monitor := createAlertingMonitor(t, repo, true, 2, 1)
	for _, location := range []string{"ap-south", "eu-west", "us-east"} {
		if _, err := db.Exec(`INSERT INTO worker_locations (location, last_seen_at) VALUES ($1, NOW())`, location); err != nil {
			t.Fatal(err)
		}
	}
	// An inactive location that is down does not count.
	if _, err := db.Exec(`INSERT INTO worker_locations (location, last_seen_at) VALUES ('old', NOW() - INTERVAL '1 hour')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO monitor_locations (monitor_id, location, down, consecutive_failures) VALUES ($1, 'old', TRUE, 9)`, monitor.ID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)

	// eu-west reaches the threshold alone: 1 of 3 is not a majority.
	recordAt(t, results, monitor.ID, "eu-west", domain.ProbeStatusFailure, now)
	if c := recordAt(t, results, monitor.ID, "eu-west", domain.ProbeStatusFailure, now.Add(time.Second)); c.Transition != domain.IncidentUnchanged {
		t.Fatalf("one location down: %s", c.Transition)
	}

	// us-east joins: 2 of 3 opens the incident.
	recordAt(t, results, monitor.ID, "us-east", domain.ProbeStatusFailure, now.Add(2*time.Second))
	opened := recordAt(t, results, monitor.ID, "us-east", domain.ProbeStatusFailure, now.Add(3*time.Second))
	if opened.Transition != domain.IncidentOpened {
		t.Fatalf("two locations down: %s, want opened", opened.Transition)
	}
	incidents := readIncidents(t, db, monitor.ID)
	if len(incidents) != 1 || incidents[0].lastError.String != "down in eu-west, us-east (2 of 3): connection refused" || incidents[0].failureCount != 2 {
		t.Errorf("incident = %+v", incidents)
	}

	// The location table shows each active location's state.
	locations, err := repo.ListLocations(context.Background(), monitor.ID)
	if err != nil {
		t.Fatal(err)
	}
	var summary []string
	for _, l := range locations {
		s := l.Location
		if l.Down {
			s += ":down"
		}
		if l.LastCheck != nil {
			s += ":" + string(l.LastCheck.Status)
		}
		summary = append(summary, s)
	}
	if got := strings.Join(summary, " "); got != "ap-south eu-west:down:failure us-east:down:failure" {
		t.Errorf("locations = %s", got)
	}

	// ap-south succeeding changes nothing; eu-west recovering leaves 1 of 3.
	if c := recordAt(t, results, monitor.ID, "ap-south", domain.ProbeStatusSuccess, now.Add(4*time.Second)); c.Transition != domain.IncidentUnchanged {
		t.Fatalf("healthy location: %s", c.Transition)
	}
	if c := recordAt(t, results, monitor.ID, "eu-west", domain.ProbeStatusSuccess, now.Add(5*time.Second)); c.Transition != domain.IncidentResolved {
		t.Fatalf("eu-west recovered: %s, want resolved", c.Transition)
	}
}

func TestOneLocationKeepsThePlainRule(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	results := NewProbeResultRepository(db)
	monitor := createAlertingMonitor(t, repo, true, 1, 1)
	now := time.Now().UTC()

	// No heartbeat yet: the recording location counts as the only one, and
	// the error is stored as the probe reported it.
	if c := recordAt(t, results, monitor.ID, domain.DefaultLocation, domain.ProbeStatusFailure, now); c.Transition != domain.IncidentOpened {
		t.Fatalf("failure: %s, want opened", c.Transition)
	}
	if incidents := readIncidents(t, db, monitor.ID); incidents[0].lastError.String != "connection refused" {
		t.Errorf("last_error = %q", incidents[0].lastError.String)
	}
	if c := recordAt(t, results, monitor.ID, domain.DefaultLocation, domain.ProbeStatusSuccess, now.Add(time.Second)); c.Transition != domain.IncidentResolved {
		t.Fatalf("success: %s, want resolved", c.Transition)
	}
	page, err := results.ListByMonitorID(context.Background(), monitor.ID, 10, 0)
	if err != nil || len(page) != 2 || page[0].Location != domain.DefaultLocation {
		t.Errorf("results = %+v, %v", page, err)
	}
}

func TestListLocationsUnknownMonitor(t *testing.T) {
	_, repo := setupIntegrationDB(t)
	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "not-a-uuid"} {
		if _, err := repo.ListLocations(context.Background(), id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: %v, want ErrNotFound", id, err)
		}
	}
}

func TestDeleteInactiveLocations(t *testing.T) {
	db, repo := setupIntegrationDB(t)
	store := NewRetentionStore(db)
	ctx := context.Background()
	a := createClaimTestMonitor(t, repo, "A", true)
	b := createClaimTestMonitor(t, repo, "B", true)
	if _, err := db.Exec(`INSERT INTO worker_locations VALUES ('live', NOW()), ('gone', NOW() - INTERVAL '2 days')`); err != nil {
		t.Fatal(err)
	}
	for _, location := range []string{"live", "gone", "never"} {
		for _, m := range []domain.Monitor{a, b} {
			if _, err := db.Exec(`INSERT INTO monitor_locations (monitor_id, location) VALUES ($1, $2)`, m.ID, location); err != nil {
				t.Fatal(err)
			}
		}
	}

	cutoff := time.Now().Add(-domain.LocationExpiry)
	if deleted, err := store.DeleteLocationsInactiveSince(ctx, cutoff, 3); err != nil || deleted != 3 {
		t.Fatalf("first batch: %d, %v; want 3", deleted, err)
	}
	if deleted, err := store.DeleteLocationsInactiveSince(ctx, cutoff, 3); err != nil || deleted != 1 {
		t.Fatalf("second batch: %d, %v; want 1", deleted, err)
	}
	var schedules, locations string
	_ = db.QueryRow(`SELECT string_agg(DISTINCT location, ',') FROM monitor_locations`).Scan(&schedules)
	_ = db.QueryRow(`SELECT string_agg(location, ',') FROM worker_locations`).Scan(&locations)
	if schedules != "live" || locations != "live" {
		t.Errorf("schedules %q, locations %q; want only live", schedules, locations)
	}
}
