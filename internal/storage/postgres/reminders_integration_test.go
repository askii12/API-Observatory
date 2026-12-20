package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestIncidentReminders(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	ctx := context.Background()
	store := NewRuleStore(db)
	now := time.Now().UTC().Truncate(time.Second)

	for _, name := range []string{"slack", "hook"} {
		if _, err := db.Exec(`INSERT INTO notification_channels (name, type, url, secret) VALUES ($1, 'webhook', 'https://example.com', 'abcdefghijklmnop')`, name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO notification_channels (name, type, url, secret, enabled) VALUES ('off', 'webhook', 'https://example.com', 'abcdefghijklmnop', false)`); err != nil {
		t.Fatal(err)
	}

	// One monitor per case; each has one down incident opened 20 minutes ago.
	open := func(reminder int, alerts bool, kind domain.IncidentKind) (*domain.Monitor, string) {
		t.Helper()
		m := createAlertingMonitor(t, monitors, alerts, 1, 1)
		m.ReminderMinutes = reminder
		if err := monitors.Update(ctx, m); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := db.QueryRow(`INSERT INTO incidents (monitor_id, kind, opened_at, failure_count) VALUES ($1, $2, $3, 3) RETURNING id`,
			m.ID, kind, now.Add(-20*time.Minute)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return m, id
	}
	_, due := open(15, true, domain.IncidentKindDown)
	_, notYet := open(30, true, domain.IncidentKindDown)
	open(0, true, domain.IncidentKindDown)            // reminders off
	open(15, false, domain.IncidentKindDown)          // alerts off
	open(15, true, domain.IncidentKindLatencyAnomaly) // not down
	inMaintenance, _ := open(15, true, domain.IncidentKindDown)
	var windowID string
	if err := db.QueryRow(`INSERT INTO maintenance_windows (title, starts_at, ends_at) VALUES ('x', $1, $2) RETURNING id`,
		now.Add(-time.Hour), now.Add(time.Hour)).Scan(&windowID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO maintenance_window_monitors (window_id, monitor_id) VALUES ($1, $2)`, windowID, inMaintenance.ID); err != nil {
		t.Fatal(err)
	}
	_, acknowledged := open(15, true, domain.IncidentKindDown)
	incidents := NewIncidentRepository(db)
	by := domain.IncidentAcknowledger{KeyID: "495535e8-22f5-424b-9d70-dcffff7bf17f", Name: "ops"}
	if got, changed, err := incidents.Acknowledge(ctx, acknowledged, by, now); err != nil || !changed || got.AcknowledgedBy == nil || *got.AcknowledgedBy != by {
		t.Fatalf("acknowledge = %+v, %v, %v", got, changed, err)
	}

	reminded, queued, err := store.QueueReminders(ctx, now)
	if err != nil || reminded != 1 || queued != 2 {
		t.Fatalf("first round = %d incidents, %d notifications, %v; want 1, 2", reminded, queued, err)
	}
	var count int
	var at time.Time
	if err := db.QueryRow(`SELECT reminder_count, reminded_at FROM incidents WHERE id = $1`, due).Scan(&count, &at); err != nil || count != 1 || !at.Equal(now) {
		t.Errorf("due incident = %d at %v, %v", count, at, err)
	}
	if err := db.QueryRow(`SELECT reminder_count FROM incidents WHERE id = $1`, notYet).Scan(&count); err != nil || count != 0 {
		t.Errorf("30-minute incident reminded: %d, %v", count, err)
	}

	// Nothing is due 9 minutes later: the first was reminded at now, and
	// the 30-minute one is due 10 minutes from now.
	if reminded, _, _ := store.QueueReminders(ctx, now.Add(9*time.Minute)); reminded != 0 {
		t.Errorf("reminded again after 9 minutes: %d", reminded)
	}
	// 15 minutes later: the first again (number 2), and the 30-minute one.
	if reminded, queued, err := store.QueueReminders(ctx, now.Add(15*time.Minute)); err != nil || reminded != 2 || queued != 4 {
		t.Errorf("second round = %d, %d, %v; want 2, 4", reminded, queued, err)
	}
	var sequences []int
	rows, err := db.Query(`SELECT sequence FROM notifications WHERE incident_id = $1 AND event = 'reminder' ORDER BY sequence`, due)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var s int
		_ = rows.Scan(&s)
		sequences = append(sequences, s)
	}
	rows.Close()
	if len(sequences) != 4 || sequences[0] != 1 || sequences[3] != 2 {
		t.Errorf("sequences = %v, want two of 1 and two of 2", sequences)
	}

	// The outbox hands the reminder's number and queue time to delivery.
	deliveries, err := NewNotificationOutbox(db).ClaimDue(ctx, "w", 50, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range deliveries {
		if d.Event == domain.NotificationEventReminder && d.Incident.ID == due && d.Sequence == 2 {
			found = !d.QueuedAt.IsZero()
		}
	}
	if !found {
		t.Errorf("no reminder 2 claimed: %+v", deliveries)
	}

	// Acknowledging again changes nothing; a resolved incident is refused.
	if _, changed, err := incidents.Acknowledge(ctx, acknowledged, domain.IncidentAcknowledger{KeyID: by.KeyID, Name: "other"}, now); err != nil || changed {
		t.Errorf("second acknowledge: changed = %v, %v", changed, err)
	}
	if _, err := db.Exec(`UPDATE incidents SET resolved_at = $2 WHERE id = $1`, notYet, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := incidents.Acknowledge(ctx, notYet, by, now); !errors.Is(err, domain.ErrIncidentResolved) {
		t.Errorf("acknowledge resolved: %v", err)
	}
	if _, _, err := incidents.Acknowledge(ctx, "00000000-0000-0000-0000-000000000000", by, now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("acknowledge missing: %v", err)
	}
	if _, _, err := incidents.Acknowledge(ctx, "not-a-uuid", by, now); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("acknowledge invalid ID: %v", err)
	}
}
