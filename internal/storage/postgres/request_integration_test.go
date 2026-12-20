package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestMonitorRequestStorage(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	ctx := context.Background()

	// Created without them: GET and no headers.
	monitor := createAlertingMonitor(t, monitors, true, 1, 1)
	got, err := monitors.GetByID(ctx, monitor.ID)
	if err != nil || got.Method != domain.MethodGet || got.Headers == nil || len(got.Headers) != 0 {
		t.Fatalf("defaults = %q %v, %v", got.Method, got.Headers, err)
	}

	monitor.Method = domain.MethodHead
	monitor.Headers = []domain.RequestHeader{{Name: "Authorization", Value: "Bearer s3cret"}, {Name: "X-Tenant", Value: "acme"}}
	if err := monitors.Update(ctx, monitor); err != nil {
		t.Fatal(err)
	}

	// The scheduler hands the probe the values.
	claimed, err := newTestScheduler(t, db).ClaimDue(ctx, "worker-1", 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range claimed {
		if m.ID != monitor.ID {
			continue
		}
		found = true
		if m.Method != domain.MethodHead || len(m.Headers) != 2 || m.Headers[0] != (domain.RequestHeader{Name: "Authorization", Value: "Bearer s3cret"}) {
			t.Errorf("claimed = %q %+v", m.Method, m.Headers)
		}
	}
	if !found {
		t.Errorf("monitor not claimed: %+v", claimed)
	}

	// HEAD cannot have a body assertion, and at most 10 headers are stored.
	text := "ok"
	withBody := *monitor
	withBody.BodyContains = &text
	if err := monitors.Update(ctx, &withBody); err == nil {
		t.Error("HEAD with body_contains accepted by the database")
	}
	tooMany := *monitor
	tooMany.Headers = make([]domain.RequestHeader, 11)
	if err := monitors.Update(ctx, &tooMany); err == nil {
		t.Error("11 headers accepted by the database")
	}
}
