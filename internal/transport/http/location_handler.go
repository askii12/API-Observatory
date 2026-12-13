package httptransport

import (
	"errors"
	"net/http"

	"github.com/askii12/api-observatory/internal/domain"
)

type LocationHandler struct {
	locations domain.LocationRepository
}

func NewLocationHandler(locations domain.LocationRepository) *LocationHandler {
	return &LocationHandler{locations: locations}
}

// List reports the monitor's latest state in each active location
// (ADR-0011).
func (h *LocationHandler) List(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid monitor ID")
		return
	}

	locations, err := h.locations.ListLocations(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, "failed to list monitor locations", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"data": locations})
}
