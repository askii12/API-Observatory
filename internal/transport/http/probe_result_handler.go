package httptransport

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"

	"github.com/askii12/api-observatory/internal/domain"
)

const (
	defaultResultsLimit = 20
	maxResultsLimit     = 100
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
	limit := defaultResultsLimit
	offset := 0

	query := r.URL.Query()

	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > maxResultsLimit {
			writeError(
				w,
				http.StatusBadRequest,
				"limit must be between 1 and 100",
			)
			return
		}

		limit = parsed
	}

	if value := query.Get("offset"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			writeError(
				w,
				http.StatusBadRequest,
				"offset must be a non-negative integer",
			)
			return
		}

		offset = parsed
	}

	// 3. Check that the monitor exists.
	_, err := h.monitorRepo.GetByID(r.Context(), monitorID)

	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "monitor not found")
		return
	}

	if err != nil {
		writeError(
			w,
			http.StatusInternalServerError,
			"failed to get monitor",
		)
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
		writeError(
			w,
			http.StatusInternalServerError,
			"failed to list probe results",
		)
		return
	}

	// 5. Return paginated response.
	writeJSON(w, http.StatusOK, probeResultsResponse{
		Data:   results,
		Limit:  limit,
		Offset: offset,
	})
}
