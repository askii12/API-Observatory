package postgres

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestMonitorAssertionsStorage(t *testing.T) {
	db, monitors := setupIntegrationDB(t)
	ctx := context.Background()

	// Created without assertions (nil list): stored as {} and read back as [].
	monitor := createAlertingMonitor(t, monitors, true, 1, 1)
	got, err := monitors.GetByID(ctx, monitor.ID)
	if err != nil || got.ExpectedStatusCodes == nil || len(got.ExpectedStatusCodes) != 0 || got.BodyContains != nil {
		t.Fatalf("defaults = %+v, %v", got, err)
	}

	text := ` "status":"ok"`
	monitor.ExpectedStatusCodes, monitor.BodyContains = []int{200, 204}, &text
	if err := monitors.Update(ctx, monitor); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(monitor.ExpectedStatusCodes, []int{200, 204}) || monitor.BodyContains == nil || *monitor.BodyContains != text {
		t.Errorf("updated = %v, %v", monitor.ExpectedStatusCodes, monitor.BodyContains)
	}

	// The scheduler hands probes the same fields: a new monitor is due at once.
	claimed, err := newTestScheduler(t, db).ClaimDue(ctx, "worker-1", 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range claimed {
		if m.ID == monitor.ID {
			found = true
			if !slices.Equal(m.ExpectedStatusCodes, []int{200, 204}) || m.BodyContains == nil || *m.BodyContains != text {
				t.Errorf("claimed = %v, %v", m.ExpectedStatusCodes, m.BodyContains)
			}
		}
	}
	if !found {
		t.Errorf("monitor not claimed: %+v", claimed)
	}

	// The database enforces the limits the API checks.
	for name, update := range map[string]func(*domain.Monitor){
		"code 99": func(m *domain.Monitor) { m.ExpectedStatusCodes = []int{99} },
		"11 codes": func(m *domain.Monitor) {
			m.ExpectedStatusCodes = []int{200, 201, 202, 203, 204, 205, 206, 207, 208, 226, 299}
		},
		"empty text": func(m *domain.Monitor) { empty := ""; m.BodyContains = &empty },
	} {
		m := *monitor
		update(&m)
		if err := monitors.Update(ctx, &m); err == nil {
			t.Errorf("%s accepted by the database", name)
		}
	}
}
