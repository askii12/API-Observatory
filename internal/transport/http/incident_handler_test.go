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

type mockIncidentRepository struct {
	got       domain.IncidentFilter
	incidents []domain.Incident
	err       error
	// Acknowledge: the incident it acts on, or ackErr.
	acked  *domain.Incident
	ackErr error
}

func (m *mockIncidentRepository) Acknowledge(_ context.Context, id string, by domain.IncidentAcknowledger, at time.Time) (*domain.Incident, bool, error) {
	if m.ackErr != nil {
		return nil, false, m.ackErr
	}
	if m.acked == nil || m.acked.ID != id {
		return nil, false, domain.ErrNotFound
	}
	if m.acked.AcknowledgedAt != nil {
		copy := *m.acked
		return &copy, false, nil
	}
	m.acked.AcknowledgedAt, m.acked.AcknowledgedBy = &at, &by
	copy := *m.acked
	return &copy, true, nil
}

func (m *mockIncidentRepository) List(_ context.Context, filter domain.IncidentFilter) ([]domain.Incident, error) {
	m.got = filter
	return m.incidents, m.err
}

func newIncidentServer(monitors *mockMonitorRepository, incidents *mockIncidentRepository) http.Handler {
	handler := NewIncidentHandler(monitors, incidents, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/incidents", handler.List)
	mux.HandleFunc("GET /api/v1/monitors/{id}/incidents", handler.ListByMonitor)
	return mux
}

func TestListIncidentsFilters(t *testing.T) {
	open, resolved := true, false

	tests := []struct {
		query    string
		wantOpen *bool
	}{
		{query: "", wantOpen: nil},
		{query: "?status=open", wantOpen: &open},
		{query: "?status=resolved", wantOpen: &resolved},
	}

	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			incidents := &mockIncidentRepository{incidents: []domain.Incident{{ID: "incident-1"}}}
			server := newIncidentServer(&mockMonitorRepository{}, incidents)

			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/incidents"+tt.query, nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
			}
			got := incidents.got.Open
			if (got == nil) != (tt.wantOpen == nil) || (got != nil && *got != *tt.wantOpen) {
				t.Errorf("filter.Open = %v, want %v", got, tt.wantOpen)
			}
			if incidents.got.MonitorID != "" {
				t.Errorf("filter.MonitorID = %q, want all monitors", incidents.got.MonitorID)
			}

			var body incidentsResponse
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(body.Data) != 1 || body.Limit != defaultPageLimit || body.Offset != 0 {
				t.Errorf("body = %+v", body)
			}
		})
	}
}

func TestListIncidentsRejectsBadParameters(t *testing.T) {
	for _, query := range []string{"?status=closed", "?kind=slo", "?kind=DOWN", "?limit=0", "?limit=101", "?offset=-1"} {
		t.Run(query, func(t *testing.T) {
			server := newIncidentServer(&mockMonitorRepository{}, &mockIncidentRepository{})

			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/incidents"+query, nil))

			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
		})
	}
}

func TestListMonitorIncidents(t *testing.T) {
	monitors := &mockMonitorRepository{monitors: []domain.Monitor{{ID: alertTestMonitorID}}}
	incidents := &mockIncidentRepository{}
	server := newIncidentServer(monitors, incidents)

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/api/v1/monitors/"+alertTestMonitorID+"/incidents?limit=5&offset=10", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if incidents.got.MonitorID != alertTestMonitorID || incidents.got.Limit != 5 || incidents.got.Offset != 10 {
		t.Errorf("filter = %+v", incidents.got)
	}
}

func TestListMonitorIncidentsErrors(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		monitors   *mockMonitorRepository
		incidents  *mockIncidentRepository
		wantStatus int
	}{
		{name: "invalid ID", path: "/api/v1/monitors/nope/incidents", monitors: &mockMonitorRepository{}, incidents: &mockIncidentRepository{}, wantStatus: http.StatusBadRequest},
		{name: "unknown monitor", path: "/api/v1/monitors/" + alertTestMonitorID + "/incidents", monitors: &mockMonitorRepository{}, incidents: &mockIncidentRepository{}, wantStatus: http.StatusNotFound},
		{name: "repository error", path: "/api/v1/monitors/" + alertTestMonitorID + "/incidents",
			monitors:   &mockMonitorRepository{monitors: []domain.Monitor{{ID: alertTestMonitorID}}},
			incidents:  &mockIncidentRepository{err: errors.New("database unavailable")},
			wantStatus: http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newIncidentServer(tt.monitors, tt.incidents).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
		})
	}
}

func TestListIncidentsKindFilter(t *testing.T) {
	for query, want := range map[string]domain.IncidentKind{
		"":                                "",
		"?kind=down":                      domain.IncidentKindDown,
		"?kind=slo_burn_fast":             domain.IncidentKindSLOBurnFast,
		"?status=open&kind=slo_burn_slow": domain.IncidentKindSLOBurnSlow,
		"?kind=latency_anomaly":           domain.IncidentKindLatencyAnomaly,
	} {
		incidents := &mockIncidentRepository{}
		server := newIncidentServer(&mockMonitorRepository{}, incidents)

		rec := httptest.NewRecorder()
		server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/incidents"+query, nil))
		if rec.Code != http.StatusOK || incidents.got.Kind != want {
			t.Errorf("%q: status %d, kind %q; want 200, %q", query, rec.Code, incidents.got.Kind, want)
		}
	}
}
