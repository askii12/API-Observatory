package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type fakeSLORepository struct {
	counts      domain.SLOCounts
	err         error
	start, end  time.Time
	calledForID string
}

func (f *fakeSLORepository) CountChecks(_ context.Context, id string, start, end time.Time) (*domain.SLOCounts, error) {
	f.calledForID, f.start, f.end = id, start, end
	if f.err != nil {
		return nil, f.err
	}
	return &f.counts, nil
}

func sloRequest(t *testing.T, h *SLOHandler, id string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/monitors/"+id+"/slo", nil)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	return rec
}

func TestSLOHandler(t *testing.T) {
	target := 99.5
	monitors := &mockMonitorRepository{monitors: []domain.Monitor{
		{ID: alertTestMonitorID, Name: "API", SLOTarget: &target},
		{ID: "00000000-0000-0000-0000-000000000001", Name: "no SLO"},
	}}
	slos := &fakeSLORepository{counts: domain.SLOCounts{Window: domain.CheckCounts{Total: 200, Failed: 1}}}
	h := NewSLOHandler(monitors, slos)
	h.now = func() time.Time { return time.Date(2026, 12, 11, 12, 30, 15, 900, time.UTC) }

	rec := sloRequest(t, h, alertTestMonitorID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var report domain.SLOReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	wantEnd := time.Date(2026, 12, 11, 12, 30, 15, 0, time.UTC)
	if !slos.end.Equal(wantEnd) || !slos.start.Equal(wantEnd.Add(-28*24*time.Hour)) || slos.calledForID != alertTestMonitorID {
		t.Errorf("counted %s for [%s, %s)", slos.calledForID, slos.start, slos.end)
	}
	if report.Target != 99.5 || report.TotalChecks != 200 || report.Window != "672h0m0s" || len(report.BurnRates) != 4 {
		t.Errorf("report = %+v", report)
	}

	tests := []struct {
		name, id, wantError string
		status              int
	}{
		{"no SLO", "00000000-0000-0000-0000-000000000001", "monitor has no SLO", http.StatusNotFound},
		{"unknown monitor", "00000000-0000-0000-0000-000000000002", "monitor not found", http.StatusNotFound},
		{"invalid ID", "nope", "invalid monitor ID", http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := sloRequest(t, h, tt.id)
			var body struct{ Error string }
			_ = json.Unmarshal(rec.Body.Bytes(), &body)
			if rec.Code != tt.status || body.Error != tt.wantError {
				t.Errorf("got %d %q, want %d %q", rec.Code, body.Error, tt.status, tt.wantError)
			}
		})
	}

	slos.err = errors.New("boom")
	if rec := sloRequest(t, h, alertTestMonitorID); rec.Code != http.StatusInternalServerError {
		t.Errorf("repository error: status = %d, want 500", rec.Code)
	}
}

func TestMonitorSLOTarget(t *testing.T) {
	server := newTestServer(&mockMonitorRepository{})

	rec, monitor := doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com"}`)
	if rec.Code != http.StatusCreated || monitor.SLOTarget != nil {
		t.Fatalf("default: %d, slo_target %v; want 201 and null", rec.Code, monitor.SLOTarget)
	}
	rec, monitor = doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com", "slo_target": 99.95}`)
	if rec.Code != http.StatusCreated || monitor.SLOTarget == nil || *monitor.SLOTarget != 99.95 {
		t.Fatalf("given: %d, slo_target %v", rec.Code, monitor.SLOTarget)
	}

	for _, target := range []string{"49.9", "100", "99.9999", `"99.9"`} {
		rec, _ := doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com", "slo_target": `+target+`}`)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("slo_target %s: status = %d, want 400", target, rec.Code)
		}
	}
}

func TestUpdateMonitorSLOTarget(t *testing.T) {
	target := 99.9
	repo := &mockMonitorRepository{monitors: []domain.Monitor{{
		ID: alertTestMonitorID, Name: "API", URL: "https://example.com", IntervalSeconds: 60, TimeoutMs: 5000,
		Enabled: true, AlertsEnabled: true, FailureThreshold: 3, RecoveryThreshold: 1, SLOTarget: &target,
	}}}
	server := newTestServer(repo)
	path := "/api/v1/monitors/" + alertTestMonitorID
	const base = `"name": "API", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true`

	// Omitted keeps it, even when all alert fields are given.
	_, monitor := doJSON(t, server, http.MethodPut, path, `{`+base+`, "alerts_enabled": true, "failure_threshold": 3, "recovery_threshold": 1}`)
	if monitor.SLOTarget == nil || *monitor.SLOTarget != 99.9 {
		t.Errorf("omitted: slo_target = %v, want 99.9 kept", monitor.SLOTarget)
	}

	_, monitor = doJSON(t, server, http.MethodPut, path, `{`+base+`, "slo_target": 99}`)
	if monitor.SLOTarget == nil || *monitor.SLOTarget != 99 {
		t.Errorf("changed: slo_target = %v, want 99", monitor.SLOTarget)
	}

	_, monitor = doJSON(t, server, http.MethodPut, path, `{`+base+`, "slo_target": null}`)
	if monitor.SLOTarget != nil {
		t.Errorf("null: slo_target = %v, want cleared", *monitor.SLOTarget)
	}

	if rec, _ := doJSON(t, server, http.MethodPut, path, `{`+base+`, "slo_target": 101}`); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid: status = %d, want 400", rec.Code)
	}
}
