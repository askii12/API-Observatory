package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestDeleteProbeResultsBefore(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	results := NewProbeResultRepository(db)
	ctx := context.Background()
	monitor := createTestMonitor(t, monitorRepo)

	now := time.Now().UTC()
	for _, age := range []time.Duration{40, 35, 31, 29, 1} {
		result := domain.ProbeResult{MonitorID: monitor.ID, Status: domain.ProbeStatusSuccess, CheckedAt: now.Add(-age * 24 * time.Hour)}
		if err := results.Create(ctx, result); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := now.Add(-30 * 24 * time.Hour)

	// Batches of 2: 2, then 1 (short batch: done), then nothing.
	for i, want := range []int{2, 1, 0} {
		deleted, err := NewRetentionStore(db).DeleteProbeResultsBefore(ctx, cutoff, 2)
		if err != nil || deleted != want {
			t.Fatalf("batch %d: deleted %d, err %v; want %d", i, deleted, err, want)
		}
	}

	var left int
	if err := db.QueryRow(`SELECT COUNT(*) FROM probe_results WHERE checked_at >= $1`, cutoff).Scan(&left); err != nil || left != 2 {
		t.Errorf("results newer than the cutoff = %d, err %v; want 2 kept", left, err)
	}
}

func TestDeleteSettledNotificationsBefore(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	createTestChannel(t, NewNotificationChannelRepository(db), "ops", true)
	createTestChannel(t, NewNotificationChannelRepository(db), "dev", true)
	createTestChannel(t, NewNotificationChannelRepository(db), "qa", true)
	openIncidentWithNotifications(t, db, monitorRepo)

	// Three old notifications: sent, failed, pending. One recent sent one.
	if _, err := db.Exec(`
		WITH ranked AS (SELECT id, ROW_NUMBER() OVER (ORDER BY id) AS n FROM notifications)
		UPDATE notifications AS t
		SET created_at = NOW() - INTERVAL '40 days',
			status = CASE r.n WHEN 1 THEN 'sent' WHEN 2 THEN 'failed' ELSE 'pending' END
		FROM ranked AS r WHERE t.id = r.id
	`); err != nil {
		t.Fatal(err)
	}
	openIncidentWithNotifications(t, db, monitorRepo)
	if _, err := db.Exec(`UPDATE notifications SET status = 'sent' WHERE created_at > NOW() - INTERVAL '1 day'`); err != nil {
		t.Fatal(err)
	}

	deleted, err := NewRetentionStore(db).DeleteSettledNotificationsBefore(context.Background(), time.Now().Add(-30*24*time.Hour), 100)
	if err != nil || deleted != 2 {
		t.Fatalf("deleted %d, err %v; want the old sent and failed ones", deleted, err)
	}
	var pending, recent int
	if err := db.QueryRow(`SELECT COUNT(*) FILTER (WHERE status = 'pending'), COUNT(*) FILTER (WHERE created_at > NOW() - INTERVAL '1 day') FROM notifications`).Scan(&pending, &recent); err != nil {
		t.Fatal(err)
	}
	if pending != 1 || recent != 3 {
		t.Errorf("kept pending = %d, recent = %d; want 1 and 3", pending, recent)
	}
}

// Only one worker prunes at a time.
func TestRetentionLock(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	first, second := NewRetentionStore(db), NewRetentionStore(db)
	ctx := context.Background()

	unlock, ok, err := first.TryLock(ctx)
	if err != nil || !ok {
		t.Fatalf("first TryLock() = %v, %v; want the lock", ok, err)
	}

	if _, ok, err := second.TryLock(ctx); err != nil || ok {
		t.Fatalf("second TryLock() while held = %v, %v; want refused", ok, err)
	}

	unlock()
	unlockAgain, ok, err := second.TryLock(ctx)
	if err != nil || !ok {
		t.Fatalf("TryLock() after unlock = %v, %v; want the lock", ok, err)
	}
	unlockAgain()
}
