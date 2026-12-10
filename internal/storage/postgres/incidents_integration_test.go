package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestIncidentRepositoryList(t *testing.T) {
	db, monitorRepo := setupIntegrationDB(t)
	repo := NewIncidentRepository(db)
	ctx := context.Background()

	first := createAlertingMonitor(t, monitorRepo, true, 3, 1)
	second := createAlertingMonitor(t, monitorRepo, true, 3, 1)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	insert := func(monitorID string, hour int, resolved bool) {
		t.Helper()
		var resolvedAt any
		if resolved {
			resolvedAt = base.Add(time.Duration(hour)*time.Hour + time.Minute)
		}
		if _, err := db.Exec(`
			INSERT INTO incidents (monitor_id, opened_at, resolved_at, failure_count, last_error)
			VALUES ($1, $2, $3, 3, 'down')
		`, monitorID, base.Add(time.Duration(hour)*time.Hour), resolvedAt); err != nil {
			t.Fatalf("insert incident: %v", err)
		}
	}
	insert(first.ID, 1, true)
	insert(first.ID, 2, true)
	insert(first.ID, 3, false)
	insert(second.ID, 4, false)

	open, resolved := true, false

	tests := []struct {
		name   string
		filter domain.IncidentFilter
		want   []time.Time // opened_at, newest first
	}{
		{name: "all", filter: domain.IncidentFilter{Limit: 10},
			want: []time.Time{base.Add(4 * time.Hour), base.Add(3 * time.Hour), base.Add(2 * time.Hour), base.Add(time.Hour)}},
		{name: "open", filter: domain.IncidentFilter{Open: &open, Limit: 10},
			want: []time.Time{base.Add(4 * time.Hour), base.Add(3 * time.Hour)}},
		{name: "resolved of first", filter: domain.IncidentFilter{MonitorID: first.ID, Open: &resolved, Limit: 10},
			want: []time.Time{base.Add(2 * time.Hour), base.Add(time.Hour)}},
		{name: "paginated", filter: domain.IncidentFilter{MonitorID: first.ID, Limit: 1, Offset: 1},
			want: []time.Time{base.Add(2 * time.Hour)}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			incidents, err := repo.List(ctx, tt.filter)
			if err != nil {
				t.Fatalf("List() error = %v", err)
			}
			if len(incidents) != len(tt.want) {
				t.Fatalf("incidents = %d, want %d", len(incidents), len(tt.want))
			}
			for i, incident := range incidents {
				if !incident.OpenedAt.Equal(tt.want[i]) {
					t.Errorf("incident %d opened_at = %v, want %v", i, incident.OpenedAt, tt.want[i])
				}
				if (incident.ResolvedAt == nil) != (incident.OpenedAt.Equal(base.Add(3*time.Hour)) || incident.OpenedAt.Equal(base.Add(4*time.Hour))) {
					t.Errorf("incident %d resolved_at = %v", i, incident.ResolvedAt)
				}
				if incident.LastError == nil || *incident.LastError != "down" {
					t.Errorf("incident %d last_error = %v", i, incident.LastError)
				}
			}
		})
	}

	empty, err := repo.List(ctx, domain.IncidentFilter{MonitorID: "00000000-0000-0000-0000-000000000000", Limit: 10})
	if err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("unknown monitor: incidents = %v, err = %v; want an empty, non-nil list", empty, err)
	}

	if _, err := repo.List(ctx, domain.IncidentFilter{MonitorID: "not-a-uuid", Limit: 10}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("invalid ID: error = %v, want ErrNotFound", err)
	}
}
