package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

const testMonitorID = "495535e8-22f5-424b-9d70-dcffff7bf17f"

type mockProbeResultRepository struct {
	results []domain.ProbeResult
	err     error

	called    bool
	monitorID string
	limit     int
	offset    int
}

func (m *mockProbeResultRepository) Create(
	ctx context.Context,
	result domain.ProbeResult,
) error {
	return nil
}

func (m *mockProbeResultRepository) ListByMonitorID(
	ctx context.Context,
	monitorID string,
	limit int,
	offset int,
) ([]domain.ProbeResult, error) {
	m.called = true
	m.monitorID = monitorID
	m.limit = limit
	m.offset = offset

	if m.err != nil {
		return nil, m.err
	}

	if m.results == nil {
		return []domain.ProbeResult{}, nil
	}

	return m.results, nil
}

func newProbeResultRequest(
	id string,
	query string,
) *http.Request {
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v1/monitors/"+id+"/results"+query,
		nil,
	)

	req.SetPathValue("id", id)

	return req
}

func TestProbeResultHandlerListSuccess(t *testing.T) {
	monitorRepo := &mockMonitorRepository{
		monitors: []domain.Monitor{
			{ID: testMonitorID},
		},
	}

	resultRepo := &mockProbeResultRepository{
		results: []domain.ProbeResult{
			{
				ID:        "result-1",
				MonitorID: testMonitorID,
				Status:    domain.ProbeStatusSuccess,
				LatencyMs: 125,
			},
		},
	}

	handler := NewProbeResultHandler(monitorRepo, resultRepo)

	req := newProbeResultRequest(
		testMonitorID,
		"?limit=10&offset=5",
	)
	rec := httptest.NewRecorder()

	handler.List(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if !resultRepo.called {
		t.Fatal("expected result repository to be called")
	}

	if resultRepo.monitorID != testMonitorID {
		t.Errorf("expected monitor ID %q, got %q",
			testMonitorID, resultRepo.monitorID)
	}

	if resultRepo.limit != 10 {
		t.Errorf("expected limit 10, got %d", resultRepo.limit)
	}

	if resultRepo.offset != 5 {
		t.Errorf("expected offset 5, got %d", resultRepo.offset)
	}

	var response probeResultsResponse

	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if response.Limit != 10 {
		t.Errorf("expected response limit 10, got %d", response.Limit)
	}

	if response.Offset != 5 {
		t.Errorf("expected response offset 5, got %d", response.Offset)
	}

	if len(response.Data) != 1 {
		t.Fatalf("expected 1 result, got %d", len(response.Data))
	}
}

func TestProbeResultHandlerDefaultPagination(t *testing.T) {
	monitorRepo := &mockMonitorRepository{
		monitors: []domain.Monitor{
			{ID: testMonitorID},
		},
	}

	resultRepo := &mockProbeResultRepository{}

	handler := NewProbeResultHandler(monitorRepo, resultRepo)

	req := newProbeResultRequest(testMonitorID, "")
	rec := httptest.NewRecorder()

	handler.List(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	if resultRepo.limit != defaultResultsLimit {
		t.Errorf("expected default limit %d, got %d",
			defaultResultsLimit, resultRepo.limit)
	}

	if resultRepo.offset != 0 {
		t.Errorf("expected default offset 0, got %d", resultRepo.offset)
	}
}
func TestProbeResultHandlerOffsetBeyondResults(t *testing.T) {
	monitorRepo := &mockMonitorRepository{
		monitors: []domain.Monitor{
			{ID: testMonitorID},
		},
	}

	resultRepo := &mockProbeResultRepository{
		results: []domain.ProbeResult{},
	}

	handler := NewProbeResultHandler(monitorRepo, resultRepo)

	req := newProbeResultRequest(testMonitorID, "?limit=10&offset=100")
	rec := httptest.NewRecorder()

	handler.List(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	var response probeResultsResponse

	if err := json.NewDecoder(rec.Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if response.Data == nil {
		t.Fatal("expected non-nil empty data array")
	}

	if len(response.Data) != 0 {
		t.Errorf("expected 0 results, got %d", len(response.Data))
	}

	if response.Limit != 10 || response.Offset != 100 {
		t.Errorf(
			"expected limit=10 and offset=100, got limit=%d offset=%d",
			response.Limit,
			response.Offset,
		)
	}
}

func TestProbeResultHandlerInvalidMonitorID(t *testing.T) {
	monitorRepo := &mockMonitorRepository{}
	resultRepo := &mockProbeResultRepository{}

	handler := NewProbeResultHandler(monitorRepo, resultRepo)

	req := newProbeResultRequest("invalid-id", "")
	rec := httptest.NewRecorder()

	handler.List(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected status 400, got %d", rec.Code)
	}

	if resultRepo.called {
		t.Fatal("result repository should not be called")
	}
}

func TestProbeResultHandlerMonitorNotFound(t *testing.T) {
	monitorRepo := &mockMonitorRepository{}
	resultRepo := &mockProbeResultRepository{}

	handler := NewProbeResultHandler(monitorRepo, resultRepo)

	req := newProbeResultRequest(testMonitorID, "")
	rec := httptest.NewRecorder()

	handler.List(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected status 404, got %d", rec.Code)
	}

	if resultRepo.called {
		t.Fatal("result repository should not be called")
	}
}

func TestProbeResultHandlerInvalidPagination(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{name: "non-numeric limit", query: "?limit=abc"},
		{name: "zero limit", query: "?limit=0"},
		{name: "negative limit", query: "?limit=-1"},
		{name: "limit above maximum", query: "?limit=101"},
		{name: "non-numeric offset", query: "?offset=abc"},
		{name: "negative offset", query: "?offset=-1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			monitorRepo := &mockMonitorRepository{
				monitors: []domain.Monitor{
					{ID: testMonitorID},
				},
			}

			resultRepo := &mockProbeResultRepository{}
			handler := NewProbeResultHandler(monitorRepo, resultRepo)

			req := newProbeResultRequest(testMonitorID, tt.query)
			rec := httptest.NewRecorder()

			handler.List(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Errorf("expected status 400, got %d", rec.Code)
			}

			if resultRepo.called {
				t.Error("result repository should not be called")
			}
		})
	}
}

func TestProbeResultHandlerRepositoryErrors(t *testing.T) {
	t.Run("monitor repository error", func(t *testing.T) {
		monitorRepo := &mockMonitorRepository{
			err: errors.New("database unavailable"),
		}

		resultRepo := &mockProbeResultRepository{}
		handler := NewProbeResultHandler(monitorRepo, resultRepo)

		req := newProbeResultRequest(testMonitorID, "")
		rec := httptest.NewRecorder()

		handler.List(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Errorf("expected status 500, got %d", rec.Code)
		}

		if resultRepo.called {
			t.Fatal("result repository should not be called")
		}
	})

	t.Run("result repository error", func(t *testing.T) {
		monitorRepo := &mockMonitorRepository{
			monitors: []domain.Monitor{
				{ID: testMonitorID},
			},
		}

		resultRepo := &mockProbeResultRepository{
			err: errors.New("database unavailable"),
		}

		handler := NewProbeResultHandler(monitorRepo, resultRepo)

		req := newProbeResultRequest(testMonitorID, "")
		rec := httptest.NewRecorder()

		handler.List(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Errorf("expected status 500, got %d", rec.Code)
		}
	})
}
