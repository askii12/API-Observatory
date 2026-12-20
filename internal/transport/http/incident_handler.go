package httptransport

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type IncidentHandler struct {
	monitorRepo  domain.MonitorRepository
	incidentRepo domain.IncidentRepository
	audit        *Auditor
	now          func() time.Time
}

func NewIncidentHandler(
	monitorRepo domain.MonitorRepository,
	incidentRepo domain.IncidentRepository,
	audit *Auditor,
) *IncidentHandler {
	return &IncidentHandler{monitorRepo: monitorRepo, incidentRepo: incidentRepo, audit: audit, now: time.Now}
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

// Acknowledge serves POST /api/v1/incidents/{id}/acknowledge (ADR-0023):
// it records which key took an open incident, which stops its reminders.
// Acknowledging again returns the incident unchanged; a resolved incident
// is a 409.
func (h *IncidentHandler) Acknowledge(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid incident ID")
		return
	}
	key, ok := r.Context().Value(apiKeyContextKey{}).(*domain.APIKey)
	if !ok {
		// The route requires a key; reaching here is a wiring bug.
		writeInternalError(w, r, "failed to acknowledge incident", errNoAuditActor)
		return
	}

	by := domain.IncidentAcknowledger{KeyID: key.ID, Name: key.Name}
	incident, changed, err := h.incidentRepo.Acknowledge(r.Context(), id, by, h.now().UTC())
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "incident not found")
		return
	case errors.Is(err, domain.ErrIncidentResolved):
		writeError(w, http.StatusConflict, "incident is resolved")
		return
	case err != nil:
		writeInternalError(w, r, "failed to acknowledge incident", err)
		return
	}

	if changed {
		h.audit.acknowledged(r, incident, h.incidentName(r, incident))
	}
	writeJSON(w, http.StatusOK, incident)
}

// incidentName names an incident in the audit log: its monitor and kind,
// such as "payments (down)"; the kind alone if the monitor is gone.
func (h *IncidentHandler) incidentName(r *http.Request, incident *domain.Incident) string {
	monitor, err := h.monitorRepo.GetByID(r.Context(), incident.MonitorID)
	if err != nil {
		return string(incident.Kind)
	}
	return monitor.Name + " (" + string(incident.Kind) + ")"
}
