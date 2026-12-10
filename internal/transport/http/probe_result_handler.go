package httptransport

import (
	"errors"
	"net/http"

	"github.com/askii12/api-observatory/internal/domain"
)

type ProbeResultHandler struct {
	monitorRepo domain.MonitorRepository
	resultRepo  domain.ProbeResultRepository
}

func NewProbeResultHandler(
	monitorRepo domain.MonitorRepository,
	resultRepo domain.ProbeResultRepository,
) *ProbeResultHandler {
	return &ProbeResultHandler{
		monitorRepo: monitorRepo,
		resultRepo:  resultRepo,
	}
}

type probeResultsResponse struct {
	Data   []domain.ProbeResult `json:"data"`
	Limit  int                  `json:"limit"`
	Offset int                  `json:"offset"`
}

func (h *ProbeResultHandler) List(w http.ResponseWriter, r *http.Request) {
	// 1. Validate monitor ID.
	monitorID := r.PathValue("id")

	if !uuidPattern.MatchString(monitorID) {
		writeError(w, http.StatusBadRequest, "invalid monitor ID")
		return
	}

	// 2. Parse pagination parameters.
	limit, offset, err := parsePagination(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	// 3. Check that the monitor exists.
	_, err = h.monitorRepo.GetByID(r.Context(), monitorID)

	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}

	if err != nil {
		writeInternalError(w, r, "failed to get monitor", err)
		return
	}

	// 4. Retrieve probe results.
	results, err := h.resultRepo.ListByMonitorID(
		r.Context(),
		monitorID,
		limit,
		offset,
	)
	if err != nil {
		writeInternalError(w, r, "failed to list probe results", err)
		return
	}

	// 5. Return paginated response.
	writeJSON(w, http.StatusOK, probeResultsResponse{
		Data:   results,
		Limit:  limit,
		Offset: offset,
	})
}
