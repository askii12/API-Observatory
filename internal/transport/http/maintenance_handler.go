package httptransport

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// MaintenanceHandler serves /api/v1/maintenance-windows (ADR-0016).
type MaintenanceHandler struct {
	repo  domain.MaintenanceRepository
	audit *Auditor
	now   func() time.Time
}

// NewMaintenanceHandler records changes with audit; nil records nothing.
func NewMaintenanceHandler(repo domain.MaintenanceRepository, audit *Auditor) *MaintenanceHandler {
	return &MaintenanceHandler{repo: repo, audit: audit, now: time.Now}
}

// maintenanceRequest is the body of both POST and PUT: every field is
// required. Times are RFC 3339 and stored in UTC.
type maintenanceRequest struct {
	Title      string    `json:"title"`
	StartsAt   time.Time `json:"starts_at"`
	EndsAt     time.Time `json:"ends_at"`
	MonitorIDs []string  `json:"monitor_ids"`
}

type maintenanceListResponse struct {
	Data   []domain.MaintenanceWindow `json:"data"`
	Limit  int                        `json:"limit"`
	Offset int                        `json:"offset"`
}

// window decodes and validates the body; it writes the error response and
// returns nil when the body is not acceptable.
func (h *MaintenanceHandler) window(w http.ResponseWriter, r *http.Request, now time.Time) *domain.MaintenanceWindow {
	var req maintenanceRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return nil
	}
	window := &domain.MaintenanceWindow{
		Title:      req.Title,
		StartsAt:   req.StartsAt,
		EndsAt:     req.EndsAt,
		MonitorIDs: req.MonitorIDs,
	}
	window.Normalize()
	if message := window.Validate(now); message != "" {
		writeError(w, http.StatusBadRequest, message)
		return nil
	}
	for _, id := range window.MonitorIDs {
		if !uuidPattern.MatchString(id) {
			writeError(w, http.StatusBadRequest, "monitor_ids must be monitor IDs")
			return nil
		}
	}
	return window
}

func (h *MaintenanceHandler) Create(w http.ResponseWriter, r *http.Request) {
	now := h.now()
	window := h.window(w, r, now)
	if window == nil {
		return
	}
	if h.writeRepoError(w, r, h.repo.Create(r.Context(), window), "failed to create maintenance window") {
		return
	}
	h.audit.created(r, domain.AuditTargetMaintenanceWindow, window.ID, window.Title)
	window.State = window.StateAt(now)
	writeJSON(w, http.StatusCreated, window)
}

// List serves GET /api/v1/maintenance-windows, latest start first,
// optionally filtered by ?state=active|upcoming|past and ?monitor_id.
func (h *MaintenanceHandler) List(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := parsePagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := h.now()
	filter := domain.MaintenanceFilter{Now: now, Limit: limit, Offset: offset}

	query := r.URL.Query()
	switch query.Get("state") {
	case "":
	case "active":
		filter.State = domain.MaintenanceActive
	case "upcoming":
		filter.State = domain.MaintenanceUpcoming
	case "past":
		filter.State = domain.MaintenanceEnded
	default:
		writeError(w, http.StatusBadRequest, "state must be active, upcoming or past")
		return
	}
	if monitorID := query.Get("monitor_id"); monitorID != "" {
		if !uuidPattern.MatchString(monitorID) {
			writeError(w, http.StatusBadRequest, "invalid monitor ID")
			return
		}
		filter.MonitorID = monitorID
	}

	windows, err := h.repo.List(r.Context(), filter)
	if err != nil {
		writeInternalError(w, r, "failed to list maintenance windows", err)
		return
	}
	for i := range windows {
		windows[i].State = windows[i].StateAt(now)
	}
	writeJSON(w, http.StatusOK, maintenanceListResponse{Data: windows, Limit: limit, Offset: offset})
}

func (h *MaintenanceHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := maintenanceID(w, r)
	if !ok {
		return
	}
	window, err := h.repo.GetByID(r.Context(), id)
	if h.writeRepoError(w, r, err, "failed to get maintenance window") {
		return
	}
	window.State = window.StateAt(h.now())
	writeJSON(w, http.StatusOK, window)
}

// Update serves PUT. A window that has ended cannot change: its checks are
// already recorded (ADR-0016).
func (h *MaintenanceHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, ok := maintenanceID(w, r)
	if !ok {
		return
	}
	now := h.now()
	window := h.window(w, r, now)
	if window == nil {
		return
	}
	window.ID = id

	current, err := h.repo.GetByID(r.Context(), id)
	if h.writeRepoError(w, r, err, "failed to get maintenance window") {
		return
	}
	if current.StateAt(now) == domain.MaintenanceEnded {
		writeError(w, http.StatusConflict, domain.ErrMaintenanceEnded.Error())
		return
	}

	if h.writeRepoError(w, r, h.repo.Update(r.Context(), window), "failed to update maintenance window") {
		return
	}
	// Monitor IDs are a set: the stored ones come back sorted.
	after := *window
	after.MonitorIDs = slices.Sorted(slices.Values(window.MonitorIDs))
	h.audit.updated(r, domain.AuditTargetMaintenanceWindow, id, window.Title, current, &after)
	window.State = window.StateAt(now)
	writeJSON(w, http.StatusOK, window)
}

func (h *MaintenanceHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := maintenanceID(w, r)
	if !ok {
		return
	}
	// Read first: the audit log keeps the title of what was deleted.
	current, err := h.repo.GetByID(r.Context(), id)
	if h.writeRepoError(w, r, err, "failed to get maintenance window") {
		return
	}
	if h.writeRepoError(w, r, h.repo.Delete(r.Context(), id), "failed to delete maintenance window") {
		return
	}
	h.audit.deleted(r, domain.AuditTargetMaintenanceWindow, id, current.Title)
	w.WriteHeader(http.StatusNoContent)
}

func maintenanceID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid maintenance window ID")
		return "", false
	}
	return id, true
}

// writeRepoError writes the response for a repository error and reports
// whether there was one.
func (h *MaintenanceHandler) writeRepoError(w http.ResponseWriter, r *http.Request, err error, message string) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "maintenance window not found")
	case errors.Is(err, domain.ErrUnknownMonitor):
		writeError(w, http.StatusBadRequest, "monitor_ids names a monitor that does not exist")
	default:
		writeInternalError(w, r, message, err)
	}
	return true
}
