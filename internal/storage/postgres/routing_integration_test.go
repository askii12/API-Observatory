package postgres

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// TestNotificationRouting checks that channels with tags receive only
// incidents of monitors with any of them (ADR-0024), for incident changes
// and reminders alike.
func TestNotificationRouting(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	ctx := context.Background()
	channels := NewNotificationChannelRepository(db)

	channel := func(name string, enabled bool, tags ...string) string {
		t.Helper()
		url := "https://example.com/" + name
		c := &domain.NotificationChannel{Name: name, Type: domain.ChannelTypeWebhook, URL: &url, Secret: "abcdefghijklmnop", Enabled: enabled, Tags: tags}
		if err := channels.Create(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	all := channel("all", true)
	payments := channel("payments", true, "team:payments")
	either := channel("either", true, "team:billing", "team:payments")
	channel("off", false, "team:payments")
	search := channel("search", true, "team:search")

	got, err := channels.GetByID(ctx, either)
	if err != nil || !slices.Equal(got.Tags, []string{"team:billing", "team:payments"}) {
		t.Fatalf("stored tags = %v, %v", got.Tags, err)
	}
	if got, _ := channels.GetByID(ctx, all); got.Tags == nil || len(got.Tags) != 0 {
		t.Errorf("no tags = %#v, want empty", got.Tags)
	}

	incident := func(tags ...string) string {
		t.Helper()
		m := createAlertingMonitor(t, monitors, true, 1, 1)
		m.Tags, m.ReminderMinutes = tags, 15
		if err := monitors.Update(ctx, m); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := db.QueryRow(`INSERT INTO incidents (monitor_id, kind, opened_at, failure_count) VALUES ($1, 'down', NOW() - interval '1 hour', 3) RETURNING id`, m.ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	receivers := func(incidentID, event string) []string {
		t.Helper()
		rows, err := db.Query(`SELECT channel_id FROM notifications WHERE incident_id = $1 AND event = $2`, incidentID, event)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		slices.Sort(ids)
		return ids
	}
	sorted := func(v ...string) []string { slices.Sort(v); return v }

	for _, tc := range []struct {
		name string
		tags []string
		want []string
	}{
		{"payments", []string{"env:prod", "team:payments"}, sorted(all, payments, either)},
		{"billing", []string{"team:billing"}, sorted(all, either)},
		{"untagged", nil, []string{all}},
		{"other", []string{"team:ops"}, []string{all}},
	} {
		id := incident(tc.tags...)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		n, err := queueNotifications(ctx, tx, id, domain.IncidentOpened)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if got := receivers(id, "opened"); err != nil || n != len(tc.want) || !slices.Equal(got, tc.want) {
			t.Errorf("%s: queued %d to %v, %v; want %v", tc.name, n, got, err, tc.want)
		}
		if tc.name == "payments" {
			// Reminders route the same way.
			if _, queued, err := NewRuleStore(db).QueueReminders(ctx, time.Now()); err != nil || queued == 0 {
				t.Fatalf("reminders = %d, %v", queued, err)
			}
			if got := receivers(id, "reminder"); !slices.Equal(got, tc.want) {
				t.Errorf("reminder receivers = %v, want %v", got, tc.want)
			}
		}
	}
	if got := receivers(search, "opened"); len(got) != 0 {
		t.Errorf("search channel used: %v", got)
	}
}
