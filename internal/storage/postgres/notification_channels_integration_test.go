package postgres

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

const testChannelSecret = "0123456789abcdef-test"

func createTestChannel(t *testing.T, repo *NotificationChannelRepository, name string, enabled bool) *domain.NotificationChannel {
	t.Helper()

	channel := &domain.NotificationChannel{
		Name:    name,
		Type:    domain.ChannelTypeWebhook,
		URL:     new("https://hooks.example.com/" + name),
		Secret:  testChannelSecret,
		Enabled: enabled,
	}
	if err := repo.Create(context.Background(), channel); err != nil {
		t.Fatalf("create channel: %v", err)
	}
	return channel
}

func readChannelSecret(t *testing.T, repo *NotificationChannelRepository, id string) string {
	t.Helper()

	var secret string
	if err := repo.db.QueryRow(`SELECT secret FROM notification_channels WHERE id = $1`, id).Scan(&secret); err != nil {
		t.Fatalf("read secret: %v", err)
	}
	return secret
}

func TestNotificationChannelRepositoryCRUD(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewNotificationChannelRepository(db)
	ctx := context.Background()

	channel := createTestChannel(t, repo, "ops", true)
	if channel.ID == "" || channel.CreatedAt.IsZero() || channel.CreatedAt.Location() != time.UTC {
		t.Fatalf("created channel = %+v", channel)
	}

	got, err := repo.GetByID(ctx, channel.ID)
	if err != nil {
		t.Fatalf("GetByID() error = %v", err)
	}
	if got.Name != "ops" || got.Type != domain.ChannelTypeWebhook || !got.Enabled {
		t.Errorf("GetByID() = %+v", got)
	}
	if got.Secret != "" {
		t.Error("GetByID() read the secret; only the notifier should")
	}

	// An empty secret keeps the current one.
	update := &domain.NotificationChannel{ID: channel.ID, Name: "ops-2", Type: domain.ChannelTypeWebhook, URL: new("https://hooks.example.com/new")}
	if err := repo.Update(ctx, update); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if update.Name != "ops-2" || update.Enabled || update.UpdatedAt.Before(channel.UpdatedAt) {
		t.Errorf("updated channel = %+v", update)
	}
	if secret := readChannelSecret(t, repo, channel.ID); secret != testChannelSecret {
		t.Errorf("secret after update without one = %q, want kept", secret)
	}

	update.Secret = "a-new-secret-of-enough-length"
	if err := repo.Update(ctx, update); err != nil {
		t.Fatalf("Update() with secret error = %v", err)
	}
	if secret := readChannelSecret(t, repo, channel.ID); secret != update.Secret {
		t.Errorf("secret = %q, want replaced", secret)
	}

	createTestChannel(t, repo, "second", false)
	channels, err := repo.List(ctx)
	if err != nil || len(channels) != 2 {
		t.Fatalf("List() = %d channels, err = %v; want 2", len(channels), err)
	}
	if channels[0].Name != "second" {
		t.Errorf("List()[0] = %q, want newest first", channels[0].Name)
	}

	if err := repo.Delete(ctx, channel.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	for name, err := range map[string]error{
		"get deleted":    func() error { _, err := repo.GetByID(ctx, channel.ID); return err }(),
		"delete deleted": repo.Delete(ctx, channel.ID),
		"update deleted": repo.Update(ctx, update),
		"invalid ID":     func() error { _, err := repo.GetByID(ctx, "nope"); return err }(),
	} {
		if !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("%s: error = %v, want ErrNotFound", name, err)
		}
	}
}

func TestNotificationChannelRejectsShortSecret(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewNotificationChannelRepository(db)

	err := repo.Create(context.Background(), &domain.NotificationChannel{
		Name: "ops", Type: domain.ChannelTypeWebhook, URL: new("https://hooks.example.com"), Secret: "short", Enabled: true,
	})
	if err == nil {
		t.Fatal("Create() accepted a 5-character secret, want the CHECK to reject it")
	}
}

type notificationRow struct {
	channelID, event, status string
	attempts                 int
}

func readNotifications(t *testing.T, db *sql.DB, incidentID string) []notificationRow {
	t.Helper()

	rows, err := db.Query(`
		SELECT channel_id, event, status, attempts
		FROM notifications WHERE incident_id = $1
		ORDER BY created_at, event, channel_id
	`, incidentID)
	if err != nil {
		t.Fatalf("read notifications: %v", err)
	}
	defer rows.Close()

	var notifications []notificationRow
	for rows.Next() {
		var row notificationRow
		if err := rows.Scan(&row.channelID, &row.event, &row.status, &row.attempts); err != nil {
			t.Fatalf("scan notification: %v", err)
		}
		notifications = append(notifications, row)
	}
	return notifications
}

// Opening and resolving an incident queues one notification per enabled
// channel, in the same transaction.
func TestRecordQueuesNotificationsForEnabledChannels(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	channels := NewNotificationChannelRepository(db)
	results := NewProbeResultRepository(db)
	ctx := context.Background()

	ops := createTestChannel(t, channels, "ops", true)
	dev := createTestChannel(t, channels, "dev", true)
	createTestChannel(t, channels, "muted", false)
	monitor := createAlertingMonitor(t, monitorRepo, true, 1, 1)

	opened, err := results.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusFailure, time.Now(), "down"))
	if err != nil {
		t.Fatalf("Record(failure) error = %v", err)
	}
	if opened.Transition != domain.IncidentOpened || opened.Notifications != 2 {
		t.Fatalf("change = %+v, want opened with 2 notifications", opened)
	}

	// A failure that changes nothing queues nothing.
	if change, err := results.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusFailure, time.Now(), "down")); err != nil || change.Notifications != 0 {
		t.Fatalf("second failure: change = %+v, err = %v; want no notifications", change, err)
	}

	resolved, err := results.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusSuccess, time.Now(), ""))
	if err != nil {
		t.Fatalf("Record(success) error = %v", err)
	}
	if resolved.Transition != domain.IncidentResolved || resolved.Notifications != 2 {
		t.Fatalf("change = %+v, want resolved with 2 notifications", resolved)
	}

	notifications := readNotifications(t, db, opened.IncidentID)
	if len(notifications) != 4 {
		t.Fatalf("notifications = %+v, want 4 (2 channels × opened, resolved)", notifications)
	}
	byEvent := map[string]map[string]bool{}
	for _, n := range notifications {
		if n.status != "pending" || n.attempts != 0 {
			t.Errorf("notification = %+v, want pending with no attempts", n)
		}
		if byEvent[n.event] == nil {
			byEvent[n.event] = map[string]bool{}
		}
		byEvent[n.event][n.channelID] = true
	}
	for _, event := range []string{"opened", "resolved"} {
		if !byEvent[event][ops.ID] || !byEvent[event][dev.ID] || len(byEvent[event]) != 2 {
			t.Errorf("%s notifications went to %v, want ops and dev only", event, byEvent[event])
		}
	}
}

func TestRecordWithoutChannelsQueuesNothing(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	results := NewProbeResultRepository(db)
	monitor := createAlertingMonitor(t, monitorRepo, true, 1, 1)

	change, err := results.Record(context.Background(), probeResult(monitor.ID, domain.ProbeStatusFailure, time.Now(), "down"))
	if err != nil {
		t.Fatalf("Record() error = %v", err)
	}
	if change.Transition != domain.IncidentOpened || change.Notifications != 0 {
		t.Errorf("change = %+v, want opened with no notifications", change)
	}
}

// Deleting a channel or a monitor drops their notifications.
func TestNotificationsCascade(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	channels := NewNotificationChannelRepository(db)
	results := NewProbeResultRepository(db)
	ctx := context.Background()

	ops := createTestChannel(t, channels, "ops", true)
	createTestChannel(t, channels, "dev", true)
	monitor := createAlertingMonitor(t, monitorRepo, true, 1, 1)

	change, err := results.Record(ctx, probeResult(monitor.ID, domain.ProbeStatusFailure, time.Now(), "down"))
	if err != nil {
		t.Fatalf("Record() error = %v", err)
	}

	if err := channels.Delete(ctx, ops.ID); err != nil {
		t.Fatalf("delete channel: %v", err)
	}
	if n := readNotifications(t, db, change.IncidentID); len(n) != 1 {
		t.Errorf("after channel delete: notifications = %d, want 1", len(n))
	}

	if err := monitorRepo.Delete(ctx, monitor.ID); err != nil {
		t.Fatalf("delete monitor: %v", err)
	}
	var left int
	if err := db.QueryRow(`SELECT COUNT(*) FROM notifications`).Scan(&left); err != nil {
		t.Fatalf("count: %v", err)
	}
	if left != 0 {
		t.Errorf("after monitor delete: notifications = %d, want 0", left)
	}
}

func TestNotificationChannelGetForDelivery(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewNotificationChannelRepository(db)
	ctx := context.Background()

	channel := createTestChannel(t, repo, "ops", false)

	got, err := repo.GetForDelivery(ctx, channel.ID)
	if err != nil {
		t.Fatalf("GetForDelivery() error = %v", err)
	}
	if got.Secret != testChannelSecret || *got.URL != *channel.URL || got.Recipients != nil || got.Enabled {
		t.Errorf("GetForDelivery() = %+v", got)
	}

	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "nope"} {
		if _, err := repo.GetForDelivery(ctx, id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("GetForDelivery(%q) error = %v, want ErrNotFound", id, err)
		}
	}
}
