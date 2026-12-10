package httptransport

import (
	"context"
	"encoding/json"
	"github.com/askii12/api-observatory/internal/domain"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseAnalyticsParameters_Defaults(t *testing.T) {
	req := httptest.NewRequest("GET", "/analytics", nil)

	before := time.Now().UTC()
	from, to, bucket, err := parseAnalyticsParameters(req)
	after := time.Now().UTC()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if bucket != 5*time.Minute {
		t.Errorf("expected default bucket 5m, got %s", bucket)
	}

	if to.Sub(from) != 24*time.Hour {
		t.Errorf("expected default range 24h, got %s", to.Sub(from))
	}

	if to.Before(before) || to.After(after) {
		t.Errorf("expected to to be close to current time, got %s", to)
	}
}

func TestParseAnalyticsParameters_ExplicitValues(t *testing.T) {
	req := httptest.NewRequest(
		"GET",
		"/analytics?from=2026-12-01T10:00:00Z&to=2026-12-01T12:00:00Z&bucket=10m",
		nil,
	)

	from, to, bucket, err := parseAnalyticsParameters(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !from.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("unexpected from: %s", from)
	}

	if !to.Equal(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("unexpected to: %s", to)
	}

	if bucket != 10*time.Minute {
		t.Errorf("expected bucket 10m, got %s", bucket)
	}
}

func TestParseAnalyticsParameters_InvalidValues(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{
			name:  "only from",
			query: "?from=2026-12-01T10:00:00Z",
		},
		{
			name:  "only to",
			query: "?to=2026-12-01T12:00:00Z",
		},
		{
			name:  "empty from",
			query: "?from=&to=2026-12-01T12:00:00Z",
		},
		{
			name:  "invalid from",
			query: "?from=invalid&to=2026-12-01T12:00:00Z",
		},
		{
			name:  "invalid to",
			query: "?from=2026-12-01T10:00:00Z&to=invalid",
		},
		{
			name:  "from after to",
			query: "?from=2026-12-01T13:00:00Z&to=2026-12-01T12:00:00Z",
		},
		{
			name:  "range exceeds 7 days",
			query: "?from=2026-12-01T00:00:00Z&to=2026-12-09T00:00:00Z",
		},
		{
			name:  "invalid bucket",
			query: "?bucket=abc",
		},
		{
			name:  "bucket below minimum",
			query: "?bucket=30s",
		},
		{
			name:  "bucket above maximum",
			query: "?bucket=25h",
		},
		{
			name:  "empty bucket",
			query: "?bucket=",
		},
		{
			name:  "too many buckets",
			query: "?from=2026-12-01T00:00:00Z&to=2026-12-01T17:01:00Z&bucket=1m",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/analytics"+tt.query, nil)

			_, _, _, err := parseAnalyticsParameters(req)
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
		})
	}
}

type mockAnalyticsRepository struct {
	metrics      *domain.MonitorMetrics
	availability []domain.AvailabilityBucket
	latency      []domain.LatencyBucket

	metricsErr      error
	availabilityErr error
	latencyErr      error

	gotMonitorID string
	gotFrom      time.Time
	gotTo        time.Time
	gotBucket    time.Duration
}

func (m *mockAnalyticsRepository) GetMonitorMetrics(
	ctx context.Context,
	monitorID string,
	from time.Time,
	to time.Time,
) (*domain.MonitorMetrics, error) {
	m.gotMonitorID = monitorID
	m.gotFrom = from
	m.gotTo = to

	return m.metrics, m.metricsErr
}

func (m *mockAnalyticsRepository) GetAvailabilityTimeline(
	ctx context.Context,
	monitorID string,
	from time.Time,
	to time.Time,
	bucketSize time.Duration,
) ([]domain.AvailabilityBucket, error) {
	m.gotBucket = bucketSize
	return m.availability, m.availabilityErr
}

func (m *mockAnalyticsRepository) GetLatencyTimeline(
	ctx context.Context,
	monitorID string,
	from time.Time,
	to time.Time,
	bucketSize time.Duration,
) ([]domain.LatencyBucket, error) {
	return m.latency, m.latencyErr
}

func TestAnalyticsHandler_Get_Success(t *testing.T) {
	monitorID := "495535e8-22f5-424b-9d70-dcffff7bf17f"

	from := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	rate := 98.5

	monitorRepo := &mockMonitorRepository{
		monitors: []domain.Monitor{
			{ID: monitorID},
		},
	}

	analyticsRepo := &mockAnalyticsRepository{
		metrics: &domain.MonitorMetrics{
			MonitorID:     monitorID,
			From:          from,
			To:            to,
			TotalChecks:   100,
			SuccessChecks: 98,
			FailedChecks:  2,
			SuccessRate:   &rate,
		},
		availability: []domain.AvailabilityBucket{
			{
				From:             from,
				To:               to,
				TotalChecks:      100,
				SuccessChecks:    98,
				FailedChecks:     2,
				AvailabilityRate: &rate,
			},
		},
		latency: []domain.LatencyBucket{
			{
				From:        from,
				To:          to,
				SampleCount: 98,
				AverageMs:   120,
				MinMs:       50,
				MaxMs:       300,
				P50Ms:       110,
				P95Ms:       250,
				P99Ms:       290,
			},
		},
	}

	mux := http.NewServeMux()
	handler := NewAnalyticsHandler(monitorRepo, analyticsRepo)

	mux.HandleFunc(
		"GET /api/v1/monitors/{id}/analytics",
		handler.Get,
	)

	url := "/api/v1/monitors/" + monitorID +
		"/analytics?from=2026-12-01T10:00:00Z" +
		"&to=2026-12-01T12:00:00Z&bucket=10m"

	req := httptest.NewRequest(http.MethodGet, url, nil)
	rec := httptest.NewRecorder()

	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var response analyticsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if response.Metrics == nil {
		t.Fatal("expected metrics in response")
	}

	if response.Metrics.TotalChecks != 100 {
		t.Errorf("expected 100 total checks, got %d", response.Metrics.TotalChecks)
	}

	if len(response.AvailabilityTimeline) != 1 {
		t.Errorf("expected 1 availability bucket, got %d", len(response.AvailabilityTimeline))
	}

	if len(response.LatencyTimeline) != 1 {
		t.Errorf("expected 1 latency bucket, got %d", len(response.LatencyTimeline))
	}

	if response.Bucket != "10m0s" {
		t.Errorf("expected bucket 10m0s, got %s", response.Bucket)
	}

	if analyticsRepo.gotMonitorID != monitorID {
		t.Errorf("unexpected monitor ID passed to repository: %s", analyticsRepo.gotMonitorID)
	}

	if !analyticsRepo.gotFrom.Equal(from) || !analyticsRepo.gotTo.Equal(to) {
		t.Error("unexpected time range passed to repository")
	}

	if analyticsRepo.gotBucket != 10*time.Minute {
		t.Errorf("expected repository bucket 10m, got %s", analyticsRepo.gotBucket)
	}
}

func TestAnalyticsHandler_Get_InvalidMonitorID(t *testing.T) {
	monitorRepo := &mockMonitorRepository{}
	analyticsRepo := &mockAnalyticsRepository{}

	handler := NewAnalyticsHandler(monitorRepo, analyticsRepo)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/monitors/invalid/analytics",
		nil,
	)
	req.SetPathValue("id", "invalid")

	rec := httptest.NewRecorder()
	handler.Get(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected status 400, got %d", rec.Code)
	}
}

func TestAnalyticsHandler_Get_MonitorNotFound(t *testing.T) {
	monitorRepo := &mockMonitorRepository{}
	analyticsRepo := &mockAnalyticsRepository{}

	handler := NewAnalyticsHandler(monitorRepo, analyticsRepo)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/monitors/495535e8-22f5-424b-9d70-dcffff7bf17f/analytics",
		nil,
	)
	req.SetPathValue("id", "495535e8-22f5-424b-9d70-dcffff7bf17f")

	rec := httptest.NewRecorder()
	handler.Get(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected status 404, got %d", rec.Code)
	}
}

func TestParseAnalyticsParameters_NormalizesToUTC(t *testing.T) {
	req := httptest.NewRequest(
		"GET",
		"/analytics?from=2026-12-01T15:00:00%2B05:00&to=2026-12-01T17:00:00%2B05:00",
		nil,
	)

	from, to, _, err := parseAnalyticsParameters(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for name, value := range map[string]time.Time{"from": from, "to": to} {
		if value.Location() != time.UTC {
			t.Errorf("%s location = %v, want UTC", name, value.Location())
		}
	}
	if got := from.Format(time.RFC3339); got != "2026-12-01T10:00:00Z" {
		t.Errorf("from = %s, want the same instant in UTC", got)
	}
	if got := to.Format(time.RFC3339); got != "2026-12-01T12:00:00Z" {
		t.Errorf("to = %s, want the same instant in UTC", got)
	}
}
