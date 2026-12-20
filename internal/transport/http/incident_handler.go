package httptransport

import (
	"errors"
	"net/http"
	"slices"

	"github.com/askii12/api-observatory/internal/domain"
)

type IncidentHandler struct {
	monitorRepo  domain.MonitorRepository
	incidentRepo domain.IncidentRepository
}

func NewIncidentHandler(
	monitorRepo domain.MonitorRepository,
	incidentRepo domain.IncidentRepository,
) *IncidentHandler {
	return &IncidentHandler{monitorRepo: monitorRepo, incidentRepo: incidentRepo}
}

type incidentsResponse struct {
	Data   []domain.Incident `json:"data"`
	Limit  int               `json:"limit"`
	Offset int               `json:"offset"`
}

// List serves GET /api/v1/incidents: incidents of all monitors, newest
// first, optionally filtered by ?status=open|resolved and
// ?kind=down|slo_burn_fast|slo_burn_slow|latency_anomaly|tls_expiry.
func (h *IncidentHandler) List(w http.ResponseWriter, r *http.Request) {
	h.list(w, r, "")
}

// ListByMonitor serves GET /api/v1/monitors/{id}/incidents.
func (h *IncidentHandler) ListByMonitor(w http.ResponseWriter, r *http.Request) {
	monitorID := r.PathValue("id")
	if !uuidPattern.MatchString(monitorID) {
		writeError(w, http.StatusBadRequest, "invalid monitor ID")
		return
	}
	h.list(w, r, monitorID)
}

func (h *IncidentHandler) list(w http.ResponseWriter, r *http.Request, monitorID string) {
	limit, offset, err := parsePagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	filter := domain.IncidentFilter{MonitorID: monitorID, Limit: limit, Offset: offset}

	switch r.URL.Query().Get("status") {
	case "":
	case "open":
		open := true
		filter.Open = &open
	case "resolved":
		open := false
		filter.Open = &open
	default:
		writeError(w, http.StatusBadRequest, "status must be open or resolved")
		return
	}

	if kind := r.URL.Query().Get("kind"); kind != "" {
		if !slices.Contains(domain.IncidentKinds, domain.IncidentKind(kind)) {
			writeError(w, http.StatusBadRequest, "kind must be down, slo_burn_fast, slo_burn_slow, latency_anomaly or tls_expiry")
			return
		}
		filter.Kind = domain.IncidentKind(kind)
	}

	// An empty list must not hide a mistyped monitor ID.
	if monitorID != "" {
		_, err := h.monitorRepo.GetByID(r.Context(), monitorID)
		if errors.Is(err, domain.ErrNotFound) {
			writeError(w, http.StatusNotFound, "monitor not found")
			return
		}
		if err != nil {
			writeInternalError(w, r, "failed to get monitor", err)
			return
		}
	}

	incidents, err := h.incidentRepo.List(r.Context(), filter)
	if err != nil {
		writeInternalError(w, r, "failed to list incidents", err)
		return
	}

	writeJSON(w, http.StatusOK, incidentsResponse{Data: incidents, Limit: limit, Offset: offset})
}
