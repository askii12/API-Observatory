package httptransport

import (
	"errors"
	"net/http"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// summaryWriteTimeout is how long the response may take: a summary may run
// past the server's write timeout (ADR-0012).
const summaryWriteTimeout = 90 * time.Second

type SummaryHandler struct {
	store      domain.SummaryStore
	summarizer domain.IncidentSummarizer
	now        func() time.Time
}

// NewSummaryHandler serves incident summaries; a nil summarizer means they
// are not configured.
func NewSummaryHandler(store domain.SummaryStore, summarizer domain.IncidentSummarizer) *SummaryHandler {
	return &SummaryHandler{store: store, summarizer: summarizer, now: time.Now}
}

// Create serves POST /api/v1/incidents/{id}/summary: it writes the
// incident's AI summary, replacing any earlier one, and returns the
// incident.
func (h *SummaryHandler) Create(w http.ResponseWriter, r *http.Request) {
	if h.summarizer == nil {
		writeError(w, http.StatusServiceUnavailable, domain.ErrSummariesDisabled.Error())
		return
	}
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid incident ID")
		return
	}
	// Best effort: a writer that cannot extend the deadline keeps the
	// server's.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(summaryWriteTimeout))

	input, err := h.store.SummaryInput(r.Context(), id, h.now().UTC())
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "incident not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, "failed to read incident", err)
		return
	}

	summary, err := h.summarizer.Summarize(r.Context(), *input)
	if errors.Is(err, domain.ErrSummaryRefused) {
		writeError(w, http.StatusBadGateway, domain.ErrSummaryRefused.Error())
		return
	}
	if err != nil {
		LoggerFromContext(r.Context()).ErrorContext(r.Context(), "summarise incident failed", "incident_id", id, "error", err)
		writeError(w, http.StatusBadGateway, "summary failed")
		return
	}

	incident, err := h.store.SaveSummary(r.Context(), id, summary, h.now().UTC())
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "incident not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, "failed to save summary", err)
		return
	}
	writeJSON(w, http.StatusOK, incident)
}
