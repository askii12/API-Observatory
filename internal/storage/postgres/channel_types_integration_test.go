package postgres

import (
	"context"
	"slices"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestSlackAndEmailChannels(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewNotificationChannelRepository(db)
	ctx := context.Background()

	slack := &domain.NotificationChannel{Name: "slack", Type: domain.ChannelTypeSlack, URL: new("https://hooks.slack.com/services/T/B/X"), Enabled: true}
	email := &domain.NotificationChannel{Name: "mail", Type: domain.ChannelTypeEmail, Recipients: []string{"ops@example.com", "dev@example.com"}, Enabled: true}
	for _, c := range []*domain.NotificationChannel{slack, email} {
		if err := repo.Create(ctx, c); err != nil {
			t.Fatalf("create %s: %v", c.Type, err)
		}
	}
	if email.URL != nil || !slices.Equal(email.Recipients, []string{"ops@example.com", "dev@example.com"}) || slack.Recipients != nil {
		t.Errorf("created: email %+v, slack %+v", email, slack)
	}

	email.Recipients = []string{"oncall@example.com"}
	if err := repo.Update(ctx, email); err != nil || !slices.Equal(email.Recipients, []string{"oncall@example.com"}) {
		t.Fatalf("update recipients: %+v, %v", email.Recipients, err)
	}
	got, err := repo.GetForDelivery(ctx, email.ID)
	if err != nil || got.Secret != "" || got.URL != nil || len(got.Recipients) != 1 {
		t.Errorf("GetForDelivery = %+v, %v", got, err)
	}
	listed, err := repo.List(ctx)
	if err != nil || len(listed) != 2 {
		t.Fatalf("List = %+v, %v", listed, err)
	}

	// An incident queues a notification per channel; claims carry the type
	// and the recipients.
	openIncidentWithNotifications(t, db, monitorRepo)
	deliveries, err := NewNotificationOutbox(db).ClaimDue(ctx, "w1", 10, 60_000_000_000)
	if err != nil || len(deliveries) != 2 {
		t.Fatalf("ClaimDue = %+v, %v", deliveries, err)
	}
	for _, d := range deliveries {
		switch d.ChannelType {
		case domain.ChannelTypeSlack:
			if d.ChannelURL != *slack.URL || d.ChannelSecret != "" || d.Recipients != nil {
				t.Errorf("slack delivery = %+v", d)
			}
		case domain.ChannelTypeEmail:
			if d.ChannelURL != "" || !slices.Equal(d.Recipients, []string{"oncall@example.com"}) {
				t.Errorf("email delivery = %+v", d)
			}
		default:
			t.Errorf("unexpected type %q", d.ChannelType)
		}
	}
}

// The database rejects fields that do not belong to the type, whatever the
// API checks.
func TestChannelTypeConstraints(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewNotificationChannelRepository(db)
	for name, c := range map[string]*domain.NotificationChannel{
		"email with URL":       {Name: "x", Type: domain.ChannelTypeEmail, URL: new("https://example.com"), Recipients: []string{"a@example.com"}},
		"email without anyone": {Name: "x", Type: domain.ChannelTypeEmail, Recipients: []string{}},
		"email, 11 recipients": {Name: "x", Type: domain.ChannelTypeEmail, Recipients: slices.Repeat([]string{"a@example.com"}, 11)},
		"slack with secret":    {Name: "x", Type: domain.ChannelTypeSlack, URL: new("https://hooks.slack.com/services/x"), Secret: testChannelSecret},
		"slack with recipients": {Name: "x", Type: domain.ChannelTypeSlack, URL: new("https://hooks.slack.com/services/x"),
			Recipients: []string{"a@example.com"}},
		"webhook without secret": {Name: "x", Type: domain.ChannelTypeWebhook, URL: new("https://example.com")},
		"unknown type":           {Name: "x", Type: "sms", URL: new("https://example.com")},
	} {
		if err := repo.Create(context.Background(), c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
