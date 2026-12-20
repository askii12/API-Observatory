package postgres

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestAuditRepository(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewAuditRepository(db)
	ctx := context.Background()

	const (
		keyID     = "77777777-7777-7777-7777-777777777777"
		monitorID = "495535e8-22f5-424b-9d70-dcffff7bf17f"
		channelID = "3c1f8a52-6d2e-4b7a-9f10-8e2d4c6b1a90"
	)
	keyName, requestID := "ops", "req-1"
	base := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	events := []domain.AuditEvent{
		{
			OccurredAt: base, Actor: domain.AuditActorCLI, Action: "api_key.create",
			TargetType: domain.AuditTargetAPIKey, TargetID: keyID, TargetName: "ops",
		},
		{
			OccurredAt: base.Add(time.Minute), Actor: domain.AuditActorAPIKey, ActorKeyID: new(keyID), ActorKeyName: &keyName,
			Action: "monitor.update", TargetType: domain.AuditTargetMonitor, TargetID: monitorID, TargetName: "API",
			Fields: []string{"enabled", "url"}, RequestID: &requestID,
		},
		{
			OccurredAt: base.Add(2 * time.Minute), Actor: domain.AuditActorAPIKey, ActorKeyID: new(keyID), ActorKeyName: &keyName,
			Action: "notification_channel.delete", TargetType: domain.AuditTargetNotificationChannel, TargetID: channelID, TargetName: "ops",
		},
	}
	for i := range events {
		if err := repo.Record(ctx, &events[i]); err != nil {
			t.Fatalf("Record(%d) error = %v", i, err)
		}
		if events[i].ID == "" {
			t.Fatalf("Record(%d) did not set the ID", i)
		}
	}

	all, err := repo.List(ctx, domain.AuditFilter{Limit: 10})
	if err != nil || len(all) != 3 {
		t.Fatalf("List() = %d events, %v", len(all), err)
	}
	if all[0].Action != "notification_channel.delete" || all[2].Action != "api_key.create" {
		t.Errorf("order = %s, %s, %s; want newest first", all[0].Action, all[1].Action, all[2].Action)
	}
	update := all[1]
	if !slices.Equal(update.Fields, []string{"enabled", "url"}) || update.RequestID == nil || *update.RequestID != requestID ||
		update.ActorKeyID == nil || *update.ActorKeyID != keyID || *update.ActorKeyName != "ops" || !update.OccurredAt.Equal(base.Add(time.Minute)) {
		t.Errorf("update event = %+v", update)
	}
	if cli := all[2]; cli.ActorKeyID != nil || cli.ActorKeyName != nil || cli.RequestID != nil || cli.Fields == nil || len(cli.Fields) != 0 {
		t.Errorf("cli event = %+v, want no key, no request, empty fields", cli)
	}

	since, until := base.Add(time.Minute), base.Add(2*time.Minute)
	for name, tc := range map[string]struct {
		filter domain.AuditFilter
		want   int
	}{
		"target":   {domain.AuditFilter{TargetType: domain.AuditTargetMonitor, TargetID: monitorID}, 1},
		"actor":    {domain.AuditFilter{ActorKeyID: keyID}, 2},
		"action":   {domain.AuditFilter{Action: "api_key.create"}, 1},
		"period":   {domain.AuditFilter{Since: &since, Until: &until}, 1},
		"paginate": {domain.AuditFilter{Offset: 2}, 1},
	} {
		if tc.filter.Limit == 0 {
			tc.filter.Limit = 10
		}
		got, err := repo.List(ctx, tc.filter)
		if err != nil || len(got) != tc.want {
			t.Errorf("%s: %d events, %v; want %d", name, len(got), err, tc.want)
		}
	}

	// The database refuses an API key actor without a key.
	bad := domain.AuditEvent{OccurredAt: base, Actor: domain.AuditActorAPIKey, Action: "monitor.create",
		TargetType: domain.AuditTargetMonitor, TargetID: monitorID, TargetName: "API"}
	if err := repo.Record(ctx, &bad); err == nil {
		t.Error("API key actor without a key ID accepted")
	}

	// Retention deletes events before the cutoff, oldest first.
	deleted, err := NewRetentionStore(db).DeleteAuditEventsBefore(ctx, base.Add(90*time.Second), 10)
	if err != nil || deleted != 2 {
		t.Fatalf("DeleteAuditEventsBefore() = %d, %v; want 2", deleted, err)
	}
	if left, _ := repo.List(ctx, domain.AuditFilter{Limit: 10}); len(left) != 1 || left[0].Action != "notification_channel.delete" {
		t.Errorf("left = %+v", left)
	}
}
