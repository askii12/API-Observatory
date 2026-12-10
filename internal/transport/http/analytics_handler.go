package httptransport

import (
	"errors"
	"net/http"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

const (
	defaultAnalyticsBucket = 5 * time.Minute
	minAnalyticsBucket     = time.Minute
	maxAnalyticsBucket     = 24 * time.Hour

	defaultAnalyticsRange = 24 * time.Hour
	maxAnalyticsRange     = 7 * 24 * time.Hour
	maxAnalyticsBuckets   = 1000
)

type AnalyticsHandler struct {
	monitorRepo   domain.MonitorRepository
	analyticsRepo domain.AnalyticsRepository
}

func NewAnalyticsHandler(
	monitorRepo domain.MonitorRepository,
	analyticsRepo domain.AnalyticsRepository,
) *AnalyticsHandler {
	return &AnalyticsHandler{
		monitorRepo:   monitorRepo,
		analyticsRepo: analyticsRepo,
	}
}

type analyticsResponse struct {
	Metrics              *domain.MonitorMetrics      `json:"metrics"`
	AvailabilityTimeline []domain.AvailabilityBucket `json:"availability_timeline"`
	LatencyTimeline      []domain.LatencyBucket      `json:"latency_timeline"`
	Bucket               string                      `json:"bucket"`
}

func (h *AnalyticsHandler) Get(w http.ResponseWriter, r *http.Request) {
	// 1. Validate monitor ID.
	monitorID := r.PathValue("id")

	if !uuidPattern.MatchString(monitorID) {
		writeError(w, http.StatusBadRequest, "invalid monitor ID")
		return
	}

	// 2. Parse and validate analytics parameters.
	from, to, bucketSize, err := parseAnalyticsParameters(r)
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

	// 4. Retrieve overall metrics.
	metrics, err := h.analyticsRepo.GetMonitorMetrics(
		r.Context(),
		monitorID,
		from,
		to,
	)
	if err != nil {
		writeInternalError(w, r, "failed to get monitor metrics", err)
		return
	}

	// 5. Retrieve availability timeline.
	availability, err := h.analyticsRepo.GetAvailabilityTimeline(
		r.Context(),
		monitorID,
		from,
		to,
		bucketSize,
	)
	if err != nil {
		writeInternalError(w, r, "failed to get availability timeline", err)
		return
	}

	// 6. Retrieve latency timeline.
	latency, err := h.analyticsRepo.GetLatencyTimeline(
		r.Context(),
		monitorID,
		from,
		to,
		bucketSize,
	)
	if err != nil {
		writeInternalError(w, r, "failed to get latency timeline", err)
		return
	}

	// 7. Return combined analytics response.
	writeJSON(w, http.StatusOK, analyticsResponse{
		Metrics:              metrics,
		AvailabilityTimeline: availability,
		LatencyTimeline:      latency,
		Bucket:               bucketSize.String(),
	})
}

func parseAnalyticsParameters(
	r *http.Request,
) (time.Time, time.Time, time.Duration, error) {
	query := r.URL.Query()

	fromValue, hasFrom := query["from"]
	toValue, hasTo := query["to"]

	// Both from and to must be provided together.
	if hasFrom != hasTo {
		return time.Time{}, time.Time{}, 0,
			errors.New("from and to must be provided together")
	}

	now := time.Now().UTC()

	var from time.Time
	var to time.Time

	// Use the last 24 hours by default.
	if !hasFrom {
		to = now
		from = to.Add(-defaultAnalyticsRange)
	} else {
		if len(fromValue) == 0 || len(toValue) == 0 ||
			fromValue[0] == "" || toValue[0] == "" {
			return time.Time{}, time.Time{}, 0,
				errors.New("from and to must be valid RFC3339 timestamps")
		}

		var err error

		from, err = time.Parse(time.RFC3339, fromValue[0])
		if err != nil {
			return time.Time{}, time.Time{}, 0,
				errors.New("from must be a valid RFC3339 timestamp")
		}

		to, err = time.Parse(time.RFC3339, toValue[0])
		if err != nil {
			return time.Time{}, time.Time{}, 0,
				errors.New("to must be a valid RFC3339 timestamp")
		}
	}

	// Same instant, written as UTC: the response echoes from and to, and must
	// not repeat the client's offset (see scanTimestampsInUTC in postgres).
	from, to = from.UTC(), to.UTC()

	// Validate time range.
	if !from.Before(to) {
		return time.Time{}, time.Time{}, 0,
			errors.New("from must be before to")
	}

	if to.Sub(from) > maxAnalyticsRange {
		return time.Time{}, time.Time{}, 0,
			errors.New("analytics range must not exceed 7 days")
	}

	// Parse bucket size.
	bucketSize := defaultAnalyticsBucket

	if values, exists := query["bucket"]; exists {
		if len(values) == 0 || values[0] == "" {
			return time.Time{}, time.Time{}, 0,
				errors.New("bucket must be a valid duration")
		}

		parsed, err := time.ParseDuration(values[0])
		if err != nil {
			return time.Time{}, time.Time{}, 0,
				errors.New("bucket must be a valid duration")
		}

		bucketSize = parsed
	}

	if bucketSize < minAnalyticsBucket ||
		bucketSize > maxAnalyticsBucket {
		return time.Time{}, time.Time{}, 0,
			errors.New("bucket must be between 1m and 24h")
	}

	// Prevent requests from generating too many timeline buckets.
	duration := to.Sub(from)
	bucketCount := (duration + bucketSize - 1) / bucketSize

	if bucketCount > maxAnalyticsBuckets {
		return time.Time{}, time.Time{}, 0,
			errors.New("analytics request exceeds 1000 buckets")
	}

	return from, to, bucketSize, nil
}
