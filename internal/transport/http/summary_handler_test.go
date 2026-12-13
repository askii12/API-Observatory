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

type fakeSummaryStore struct {
	inputErr error
	saved    *domain.IncidentSummary
}

func (f *fakeSummaryStore) SummaryInput(_ context.Context, id string, _ time.Time) (*domain.SummaryInput, error) {
	if f.inputErr != nil {
		return nil, f.inputErr
	}
	return &domain.SummaryInput{Incident: domain.Incident{ID: id}}, nil
}

func (f *fakeSummaryStore) SaveSummary(_ context.Context, id string, s domain.IncidentSummary, at time.Time) (*domain.Incident, error) {
	f.saved = &s
	return &domain.Incident{ID: id, Summary: &s.Text, SummaryModel: &s.Model, SummaryCreatedAt: &at}, nil
}

type fakeSummarizer struct {
	err   error
	asked string
}

func (f *fakeSummarizer) Summarize(_ context.Context, input domain.SummaryInput) (domain.IncidentSummary, error) {
	f.asked = input.Incident.ID
	if f.err != nil {
		return domain.IncidentSummary{}, f.err
	}
	return domain.IncidentSummary{Text: "eu-west was down for 12 minutes.", Model: "claude-opus-5-5"}, nil
}

const incidentID = "7c9e6679-7425-40de-944b-e07fc1f90ae7"

func postSummary(t *testing.T, store domain.SummaryStore, summarizer domain.IncidentSummarizer, id string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/incidents/{id}/summary", NewSummaryHandler(store, summarizer).Create)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/incidents/"+id+"/summary", nil))
	return rec
}

func TestSummaryHandlerCreate(t *testing.T) {
	store, summarizer := &fakeSummaryStore{}, &fakeSummarizer{}
	rec := postSummary(t, store, summarizer, incidentID)
	if rec.Code != http.StatusOK || summarizer.asked != incidentID || store.saved == nil {
		t.Fatalf("status %d, asked %q, saved %v: %s", rec.Code, summarizer.asked, store.saved, rec.Body)
	}
	var incident domain.Incident
	if err := json.Unmarshal(rec.Body.Bytes(), &incident); err != nil || incident.Summary == nil || *incident.Summary != "eu-west was down for 12 minutes." {
		t.Errorf("incident = %+v, %v", incident, err)
	}
}

func TestSummaryHandlerErrors(t *testing.T) {
	for _, c := range []struct {
		name       string
		store      *fakeSummaryStore
		summarizer domain.IncidentSummarizer
		id         string
		want       int
	}{
		{"disabled", &fakeSummaryStore{}, nil, incidentID, http.StatusServiceUnavailable},
		{"invalid ID", &fakeSummaryStore{}, &fakeSummarizer{}, "nope", http.StatusBadRequest},
		{"unknown incident", &fakeSummaryStore{inputErr: domain.ErrNotFound}, &fakeSummarizer{}, incidentID, http.StatusNotFound},
		{"store error", &fakeSummaryStore{inputErr: errors.New("db down")}, &fakeSummarizer{}, incidentID, http.StatusInternalServerError},
		{"refused", &fakeSummaryStore{}, &fakeSummarizer{err: domain.ErrSummaryRefused}, incidentID, http.StatusBadGateway},
		{"API error", &fakeSummaryStore{}, &fakeSummarizer{err: errors.New("overloaded")}, incidentID, http.StatusBadGateway},
	} {
		t.Run(c.name, func(t *testing.T) {
			if rec := postSummary(t, c.store, c.summarizer, c.id); rec.Code != c.want {
				t.Errorf("status %d, want %d: %s", rec.Code, c.want, rec.Body)
			}
			if c.store.saved != nil {
				t.Error("summary saved after a failure")
			}
		})
	}
}
