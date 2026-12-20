package httptransport

import (
	"net/http"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

const (
	defaultAuditPageLimit = 50
	maxAuditPageLimit     = 200
)

// AuditHandler serves GET /api/v1/audit-events (ADR-0020). Events cannot
// be changed or deleted through the API.
type AuditHandler struct {
	repo domain.AuditRepository
}

func NewAuditHandler(repo domain.AuditRepository) *AuditHandler {
	return &AuditHandler{repo: repo}
}

type auditListResponse struct {
	Data   []domain.AuditEvent `json:"data"`
	Limit  int                 `json:"limit"`
	Offset int                 `json:"offset"`
}

// List returns events newest first, filtered by ?target_type, ?target_id,
// ?actor_key_id, ?action, ?since and ?until (RFC 3339; since inclusive,
// until exclusive).
func (h *AuditHandler) List(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := parsePage(r, defaultAuditPageLimit, maxAuditPageLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter := domain.AuditFilter{Limit: limit, Offset: offset}
	query := r.URL.Query()

	if value := query.Get("target_type"); value != "" {
		filter.TargetType = domain.AuditTargetType(value)
		if !filter.TargetType.Valid() {
			writeError(w, http.StatusBadRequest, "target_type must be monitor, notification_channel, maintenance_window or api_key")
			return
		}
	}
	for _, p := range []struct {
		name string
		dest *string
	}{{"target_id", &filter.TargetID}, {"actor_key_id", &filter.ActorKeyID}} {
		if value := query.Get(p.name); value != "" {
			if !uuidPattern.MatchString(value) {
				writeError(w, http.StatusBadRequest, "invalid "+p.name)
				return
			}
			*p.dest = value
		}
	}
	if value := query.Get("action"); value != "" {
		if !domain.ValidAuditAction(value) {
			writeError(w, http.StatusBadRequest, "unknown action")
			return
		}
		filter.Action = value
	}
	for _, p := range []struct {
		name string
		dest **time.Time
	}{{"since", &filter.Since}, {"until", &filter.Until}} {
		if value := query.Get(p.name); value != "" {
			parsed, err := time.Parse(time.RFC3339, value)
			if err != nil {
				writeError(w, http.StatusBadRequest, p.name+" must be an RFC 3339 time")
				return
			}
			*p.dest = &parsed
		}
	}

	events, err := h.repo.List(r.Context(), filter)
	if err != nil {
		writeInternalError(w, r, "failed to list audit events", err)
		return
	}
	writeJSON(w, http.StatusOK, auditListResponse{Data: events, Limit: limit, Offset: offset})
}
