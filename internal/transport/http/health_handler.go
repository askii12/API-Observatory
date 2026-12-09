package httptransport

import (
	"context"
	"net/http"
	"time"
)

// readinessTimeout bounds the dependency check, so a readiness probe fails
// fast instead of hanging when the database is unreachable (for example,
// when packets are dropped rather than refused).
const readinessTimeout = 2 * time.Second

// Pinger checks that a dependency is reachable. *sql.DB implements it.
type Pinger interface {
	PingContext(ctx context.Context) error
}

type HealthHandler struct {
	db      Pinger
	timeout time.Duration
}

func NewHealthHandler(db Pinger) *HealthHandler {
	return &HealthHandler{db: db, timeout: readinessTimeout}
}

// Live reports that the process is running and serving HTTP.
//
// It deliberately checks no dependencies: an orchestrator restarts a process
// whose liveness check fails, and restarting the API would not fix an
// unavailable database. That condition belongs to Ready.
func (h *HealthHandler) Live(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Ready reports whether the API can serve requests: it answers 200 only if
// PostgreSQL responds within readinessTimeout, and 503 otherwise, so a load
// balancer stops routing traffic to an instance that would fail it.
func (h *HealthHandler) Ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()

	if err := h.db.PingContext(ctx); err != nil {
		LoggerFromContext(r.Context()).WarnContext(
			r.Context(),
			"readiness check failed",
			"dependency", "postgres",
			"error", err,
		)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}
