package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type fakeStatusRepo struct {
	calls int
	err   error
	from  time.Time
	until time.Duration
}

func (f *fakeStatusRepo) PublicMonitors(_ context.Context, from, now time.Time) ([]domain.PublicMonitor, error) {
	f.calls++
	f.from = from
	if f.err != nil {
		return nil, f.err
	}
	return []domain.PublicMonitor{{ID: "m1", Name: "Payments", Enabled: true, Down: true,
		Counts: map[string]domain.DayCounts{now.Format(domain.DateLayout): {Checks: 4, Failures: 1}}}}, nil
}

func (f *fakeStatusRepo) PublicMaintenance(_ context.Context, now, until time.Time) ([]domain.PublicMaintenance, error) {
	f.until = until.Sub(now)
	return []domain.PublicMaintenance{{Title: "Upgrade", StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour), MonitorIDs: []string{"m1"}}}, nil
}

func (f *fakeStatusRepo) PublicIncidents(context.Context, time.Time) ([]domain.PublicIncident, error) {
	return []domain.PublicIncident{{MonitorID: "m1", OpenedAt: time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)}}, nil
}

func getStatus(t *testing.T, h *StatusHandler) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Get(rec, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
	return rec
}

func TestStatusHandler(t *testing.T) {
	repo := &fakeStatusRepo{}
	h := NewStatusHandler(repo)
	clock := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	h.now = func() time.Time { return clock }

	rec := getStatus(t, h)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=30" {
		t.Fatalf("status %d, Cache-Control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if !repo.from.Equal(time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("from = %v, want 90 days including today", repo.from)
	}
	var page domain.StatusPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Status != domain.StatusMajorOutage || len(page.Monitors) != 1 || page.Monitors[0].Status != domain.MonitorStatusDown ||
		*page.Monitors[0].Days[domain.StatusHistoryDays-1].Availability != 0.75 || len(page.Incidents) != 1 || page.Incidents[0].Monitor != "Payments" ||
		len(page.Maintenance) != 1 || page.Maintenance[0].Monitors[0] != "Payments" || repo.until != domain.StatusMaintenanceHorizon {
		t.Errorf("page = %+v", page)
	}
	// Nothing internal: no IDs.
	if strings.Contains(rec.Body.String(), "m1") {
		t.Errorf("response leaks the monitor ID: %s", rec.Body)
	}

	// Cached for 30 seconds.
	clock = clock.Add(29 * time.Second)
	getStatus(t, h)
	if repo.calls != 1 {
		t.Errorf("calls = %d within the TTL, want 1", repo.calls)
	}
	clock = clock.Add(time.Second)
	getStatus(t, h)
	if repo.calls != 2 {
		t.Errorf("calls = %d after the TTL, want 2", repo.calls)
	}
}

func TestStatusHandlerErrorIsNotCached(t *testing.T) {
	repo := &fakeStatusRepo{err: errors.New("db down")}
	h := NewStatusHandler(repo)
	if rec := getStatus(t, h); rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "db down") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	repo.err = nil
	if rec := getStatus(t, h); rec.Code != http.StatusOK || repo.calls != 2 {
		t.Errorf("after recovery: status %d, calls %d", rec.Code, repo.calls)
	}
}
