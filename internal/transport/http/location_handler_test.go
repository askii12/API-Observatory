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

type fakeLocations struct {
	states []domain.LocationState
	err    error
	asked  string
}

func (f *fakeLocations) ListLocations(_ context.Context, monitorID string) ([]domain.LocationState, error) {
	f.asked = monitorID
	return f.states, f.err
}

func serveLocations(t *testing.T, locations domain.LocationRepository, id string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/monitors/{id}/locations", NewLocationHandler(locations).List)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/monitors/"+id+"/locations", nil))
	return rec
}

func TestLocationHandlerList(t *testing.T) {
	const id = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	checked := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	fake := &fakeLocations{states: []domain.LocationState{
		{Location: "eu-west", Down: true, LastCheck: &domain.LocationCheck{Status: domain.ProbeStatusFailure, LatencyMs: 5000, CheckedAt: checked}},
		{Location: "us-east"},
	}}

	rec := serveLocations(t, fake, id)
	if rec.Code != http.StatusOK || fake.asked != id {
		t.Fatalf("status %d, asked %q: %s", rec.Code, fake.asked, rec.Body)
	}
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data) != 2 || body.Data[0]["down"] != true || body.Data[1]["last_check"] != nil {
		t.Errorf("body = %s", rec.Body)
	}
	if check := body.Data[0]["last_check"].(map[string]any); check["status"] != "failure" || check["latency_ms"] != 5000.0 || check["checked_at"] != "2026-12-11T12:00:00Z" {
		t.Errorf("last_check = %v", check)
	}
}

func TestLocationHandlerErrors(t *testing.T) {
	if rec := serveLocations(t, &fakeLocations{}, "nope"); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid id: %d", rec.Code)
	}
	if rec := serveLocations(t, &fakeLocations{err: domain.ErrNotFound}, "7c9e6679-7425-40de-944b-e07fc1f90ae7"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown monitor: %d", rec.Code)
	}
	if rec := serveLocations(t, &fakeLocations{err: errors.New("db down")}, "7c9e6679-7425-40de-944b-e07fc1f90ae7"); rec.Code != http.StatusInternalServerError {
		t.Errorf("store error: %d", rec.Code)
	}
}
