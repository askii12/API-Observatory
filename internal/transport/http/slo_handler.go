package httptransport

import (
	"errors"
	"net/http"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

type SLOHandler struct {
	monitors domain.MonitorRepository
	slos     domain.SLORepository
	now      func() time.Time
}

func NewSLOHandler(monitors domain.MonitorRepository, slos domain.SLORepository) *SLOHandler {
	return &SLOHandler{monitors: monitors, slos: slos, now: time.Now}
}

// Get reports a monitor's availability SLO over the rolling window ending
// now (ADR-0008).
func (h *SLOHandler) Get(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid monitor ID")
		return
	}

	monitor, err := h.monitors.GetByID(r.Context(), id)
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}
	if err != nil {
		writeInternalError(w, r, "failed to get monitor", err)
		return
	}
	if monitor.SLOTarget == nil {
		writeError(w, http.StatusNotFound, domain.ErrNoSLO.Error())
		return
	}

	// Whole seconds keep the window boundaries readable in the response.
	end := h.now().UTC().Truncate(time.Second)
	start := end.Add(-domain.SLOWindow)

	counts, err := h.slos.CountChecks(r.Context(), id, start, end)
	if err != nil {
		writeInternalError(w, r, "failed to compute SLO", err)
		return
	}

	writeJSON(w, http.StatusOK, domain.NewSLOReport(id, *monitor.SLOTarget, start, end, *counts))
}
