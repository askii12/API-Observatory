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

// openIncidentWithNotifications opens an incident on a new monitor, which
// queues one notification per enabled channel.
func openIncidentWithNotifications(t *testing.T, db *sql.DB, monitorRepo *MonitorRepository) domain.IncidentChange {
	t.Helper()

	monitor := createAlertingMonitor(t, monitorRepo, true, 1, 1)
	change, err := NewProbeResultRepository(db).Record(context.Background(),
		probeResult(monitor.ID, domain.ProbeStatusFailure, time.Now(), "status 503"))
	if err != nil {
		t.Fatalf("Record() error = %v", err)
	}
	return change
}

type notificationState struct {
	status    string
	attempts  int
	lastError sql.NullString
	sentAt    sql.NullTime
	leased    bool
	dueIn     time.Duration
}

func readNotificationState(t *testing.T, db *sql.DB, id string) notificationState {
	t.Helper()

	var s notificationState
	var dueInMicros int64
	err := db.QueryRow(`
		SELECT status, attempts, last_error, sent_at, lease_owner IS NOT NULL,
			(EXTRACT(EPOCH FROM next_attempt_at - NOW()) * 1000000)::BIGINT
		FROM notifications WHERE id = $1
	`, id).Scan(&s.status, &s.attempts, &s.lastError, &s.sentAt, &s.leased, &dueInMicros)
	if err != nil {
		t.Fatalf("read notification: %v", err)
	}
	s.dueIn = time.Duration(dueInMicros) * time.Microsecond
	return s
}

func TestOutboxClaimDue(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	channels := NewNotificationChannelRepository(db)
	outbox := NewNotificationOutbox(db)
	ctx := context.Background()

	channel := createTestChannel(t, channels, "ops", true)
	change := openIncidentWithNotifications(t, db, monitorRepo)

	claimed, err := outbox.ClaimDue(ctx, "worker-a", 10, time.Minute)
	if err != nil {
		t.Fatalf("ClaimDue() error = %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed = %d, want 1", len(claimed))
	}

	d := claimed[0]
	if d.Event != "opened" || d.Attempts != 0 || d.ChannelID != channel.ID ||
		d.ChannelURL != *channel.URL || d.ChannelSecret != testChannelSecret ||
		d.Incident.ID != change.IncidentID || d.Incident.FailureCount != 1 ||
		d.Incident.LastError == nil || *d.Incident.LastError != "status 503" ||
		d.Incident.ResolvedAt != nil || d.MonitorName != "Alerting test" {
		t.Errorf("claimed delivery = %+v", d)
	}

	// Leased: not claimed again, by anyone.
	if again, err := outbox.ClaimDue(ctx, "worker-b", 10, time.Minute); err != nil || len(again) != 0 {
		t.Errorf("second claim = %d, err = %v; want none", len(again), err)
	}
}

func TestOutboxSkipsDisabledChannels(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	channels := NewNotificationChannelRepository(db)
	outbox := NewNotificationOutbox(db)
	ctx := context.Background()

	channel := createTestChannel(t, channels, "ops", true)
	openIncidentWithNotifications(t, db, monitorRepo)

	channel.Enabled = false
	channel.Secret = ""
	if err := channels.Update(ctx, channel); err != nil {
		t.Fatalf("disable channel: %v", err)
	}
	if claimed, err := outbox.ClaimDue(ctx, "worker-a", 10, time.Minute); err != nil || len(claimed) != 0 {
		t.Fatalf("claimed = %d, err = %v; want none while the channel is disabled", len(claimed), err)
	}

	channel.Enabled = true
	if err := channels.Update(ctx, channel); err != nil {
		t.Fatalf("enable channel: %v", err)
	}
	if claimed, err := outbox.ClaimDue(ctx, "worker-a", 10, time.Minute); err != nil || len(claimed) != 1 {
		t.Errorf("claimed = %d, err = %v; want the waiting notification", len(claimed), err)
	}
}

func TestOutboxSettle(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	channels := NewNotificationChannelRepository(db)
	outbox := NewNotificationOutbox(db)
	ctx := context.Background()

	createTestChannel(t, channels, "ops", true)
	openIncidentWithNotifications(t, db, monitorRepo)

	claim := func() domain.NotificationDelivery {
		t.Helper()
		claimed, err := outbox.ClaimDue(ctx, "worker-a", 1, time.Minute)
		if err != nil || len(claimed) != 1 {
			t.Fatalf("claim = %d, err = %v", len(claimed), err)
		}
		return claimed[0]
	}

	d := claim()
	if err := outbox.MarkRetry(ctx, d.ID, "worker-a", 30*time.Second, "status 503"); err != nil {
		t.Fatalf("MarkRetry() error = %v", err)
	}
	s := readNotificationState(t, db, d.ID)
	if s.status != "pending" || s.attempts != 1 || s.lastError.String != "status 503" || s.leased ||
		s.dueIn < 25*time.Second || s.dueIn > 31*time.Second {
		t.Errorf("after retry: %+v, want pending, 1 attempt, due in ~30s, unleased", s)
	}

	// Not due yet.
	if claimed, _ := outbox.ClaimDue(ctx, "worker-a", 1, time.Minute); len(claimed) != 0 {
		t.Fatal("a notification was claimed before its next attempt")
	}

	if _, err := db.Exec(`UPDATE notifications SET next_attempt_at = NOW() WHERE id = $1`, d.ID); err != nil {
		t.Fatal(err)
	}
	d = claim()
	if d.Attempts != 1 {
		t.Errorf("claimed attempts = %d, want 1", d.Attempts)
	}
	if err := outbox.MarkSent(ctx, d.ID, "worker-a"); err != nil {
		t.Fatalf("MarkSent() error = %v", err)
	}
	s = readNotificationState(t, db, d.ID)
	if s.status != "sent" || s.attempts != 2 || s.lastError.Valid || !s.sentAt.Valid || s.leased {
		t.Errorf("after sent: %+v", s)
	}

	// Settled: no longer pending, so no second outcome.
	if err := outbox.MarkFailed(ctx, d.ID, "worker-a", "late"); !errors.Is(err, domain.ErrLeaseLost) {
		t.Errorf("MarkFailed() on a sent notification: error = %v, want ErrLeaseLost", err)
	}
}

func TestOutboxMarkFailed(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	createTestChannel(t, NewNotificationChannelRepository(db), "ops", true)
	outbox := NewNotificationOutbox(db)
	ctx := context.Background()

	openIncidentWithNotifications(t, db, monitorRepo)
	claimed, err := outbox.ClaimDue(ctx, "worker-a", 1, time.Minute)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %d, err = %v", len(claimed), err)
	}

	if err := outbox.MarkFailed(ctx, claimed[0].ID, "worker-a", "status 404"); err != nil {
		t.Fatalf("MarkFailed() error = %v", err)
	}
	s := readNotificationState(t, db, claimed[0].ID)
	if s.status != "failed" || s.attempts != 1 || s.lastError.String != "status 404" || s.leased {
		t.Errorf("after failed: %+v", s)
	}
	if again, _ := outbox.ClaimDue(ctx, "worker-a", 1, time.Minute); len(again) != 0 {
		t.Error("a failed notification was claimed")
	}
}

func TestOutboxLeaseLost(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	createTestChannel(t, NewNotificationChannelRepository(db), "ops", true)
	outbox := NewNotificationOutbox(db)
	ctx := context.Background()

	openIncidentWithNotifications(t, db, monitorRepo)
	claimed, err := outbox.ClaimDue(ctx, "worker-a", 1, time.Millisecond)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("claim = %d, err = %v", len(claimed), err)
	}
	id := claimed[0].ID

	// The lease expired but nobody reclaimed it: worker-a may still settle.
	time.Sleep(5 * time.Millisecond)
	if err := outbox.MarkRetry(ctx, id, "worker-a", time.Microsecond, "timeout"); err != nil {
		t.Fatalf("MarkRetry() after expiry, not reclaimed: error = %v, want nil", err)
	}

	time.Sleep(5 * time.Millisecond)
	if _, err := outbox.ClaimDue(ctx, "worker-a", 1, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if reclaimed, err := outbox.ClaimDue(ctx, "worker-b", 1, time.Minute); err != nil || len(reclaimed) != 1 {
		t.Fatalf("reclaim by worker-b = %d, err = %v", len(reclaimed), err)
	}

	for name, err := range map[string]error{
		"MarkSent":   outbox.MarkSent(ctx, id, "worker-a"),
		"MarkRetry":  outbox.MarkRetry(ctx, id, "worker-a", time.Second, "x"),
		"MarkFailed": outbox.MarkFailed(ctx, id, "worker-a", "x"),
		"invalid ID": outbox.MarkSent(ctx, "nope", "worker-a"),
		"unknown ID": outbox.MarkSent(ctx, "00000000-0000-0000-0000-000000000000", "worker-a"),
	} {
		if !errors.Is(err, domain.ErrLeaseLost) {
			t.Errorf("%s by the old owner: error = %v, want ErrLeaseLost", name, err)
		}
	}
	if s := readNotificationState(t, db, id); s.status != "pending" || s.attempts != 1 {
		t.Errorf("state = %+v, want untouched by the old owner", s)
	}
}

// Concurrent workers never claim the same notification.
func TestOutboxConcurrentClaims(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	channels := NewNotificationChannelRepository(db)
	outbox := NewNotificationOutbox(db)

	for _, name := range []string{"a", "b", "c", "d", "e"} {
		createTestChannel(t, channels, name, true)
	}
	for range 4 {
		openIncidentWithNotifications(t, db, monitorRepo)
	}
	const total = 20

	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for w := range 6 {
		wg.Go(func() {
			for {
				claimed, err := outbox.ClaimDue(context.Background(), "worker-"+string(rune('a'+w)), 3, time.Minute)
				if err != nil {
					t.Errorf("ClaimDue() error = %v", err)
					return
				}
				if len(claimed) == 0 {
					return
				}
				mu.Lock()
				for _, d := range claimed {
					seen[d.ID]++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	if len(seen) != total {
		t.Errorf("claimed %d distinct notifications, want %d", len(seen), total)
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("notification %s claimed %d times", id, n)
		}
	}
}

func TestAlertingState(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	channels := NewNotificationChannelRepository(db)
	ctx := context.Background()

	state, err := AlertingState(ctx, db)
	if err != nil {
		t.Fatalf("AlertingState() error = %v", err)
	}
	if state != (domain.AlertingState{}) {
		t.Errorf("empty database: state = %+v, want zero", state)
	}

	createTestChannel(t, channels, "ops", true)
	createTestChannel(t, channels, "dev", true)
	first := openIncidentWithNotifications(t, db, monitorRepo)
	openIncidentWithNotifications(t, db, monitorRepo)

	// One notification overdue by 2 minutes, one waiting for a future retry,
	// one sent: neither of the last two is overdue.
	if _, err := db.Exec(`
		WITH ranked AS (
			SELECT id, ROW_NUMBER() OVER (ORDER BY id) AS n FROM notifications WHERE incident_id = $1
		)
		UPDATE notifications AS t
		SET next_attempt_at = CASE WHEN r.n = 1 THEN NOW() - INTERVAL '2 minutes' ELSE NOW() + INTERVAL '1 hour' END
		FROM ranked AS r WHERE t.id = r.id
	`, first.IncidentID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		UPDATE notifications SET status = 'sent', next_attempt_at = NOW() - INTERVAL '1 day'
		WHERE id = (SELECT id FROM notifications WHERE incident_id <> $1 ORDER BY id LIMIT 1)
	`, first.IncidentID); err != nil {
		t.Fatal(err)
	}

	state, err = AlertingState(ctx, db)
	if err != nil {
		t.Fatalf("AlertingState() error = %v", err)
	}
	if state.OpenIncidents != 2 || state.PendingNotifications != 3 {
		t.Errorf("state = %+v, want 2 open incidents and 3 pending notifications", state)
	}
	if state.OverdueAge < 119*time.Second || state.OverdueAge > 130*time.Second {
		t.Errorf("overdue = %v, want about 2 minutes", state.OverdueAge)
	}
}
