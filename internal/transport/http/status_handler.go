package httptransport

import (
	"net/http"
	"sync"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// StatusCacheTTL is how long a computed status page is served (ADR-0013).
const StatusCacheTTL = 30 * time.Second

// StatusHandler serves the public status page without authentication. It
// computes the page at most once per StatusCacheTTL, so anonymous traffic
// costs at most one set of queries per period and process.
type StatusHandler struct {
	repo domain.StatusRepository
	now  func() time.Time

	// mu is held while computing, so concurrent requests on an expired
	// cache wait for one computation instead of each querying.
	mu       sync.Mutex
	page     *domain.StatusPage
	cachedAt time.Time
}

func NewStatusHandler(repo domain.StatusRepository) *StatusHandler {
	return &StatusHandler{repo: repo, now: time.Now}
}

// Get serves GET /api/v1/status.
func (h *StatusHandler) Get(w http.ResponseWriter, r *http.Request) {
	page, err := h.current(r)
	if err != nil {
		writeInternalError(w, r, "failed to read status", err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=30")
	writeJSON(w, http.StatusOK, page)
}

func (h *StatusHandler) current(r *http.Request) (*domain.StatusPage, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now().UTC()
	if h.page != nil && now.Sub(h.cachedAt) < StatusCacheTTL {
		return h.page, nil
	}

	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	monitors, err := h.repo.PublicMonitors(r.Context(), today.AddDate(0, 0, -(domain.StatusHistoryDays-1)), now)
	if err != nil {
		return nil, err
	}
	incidents, err := h.repo.PublicIncidents(r.Context(), now.Add(-domain.StatusIncidentWindow))
	if err != nil {
		return nil, err
	}
	maintenance, err := h.repo.PublicMaintenance(r.Context(), now, now.Add(domain.StatusMaintenanceHorizon))
	if err != nil {
		return nil, err
	}
	page := domain.BuildStatusPage(monitors, incidents, maintenance, now)
	h.page, h.cachedAt = &page, now
	return h.page, nil
}
