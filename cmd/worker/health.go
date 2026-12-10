package main

import (
	"encoding/json"
	"net/http"
	"time"
)

type healthChecker interface {
	CheckHealth(now time.Time) error
}

// healthHandler answers GET /healthz on the metrics port: 200 while the poll
// loop is making progress, 503 with the reason when it is stuck (see
// Worker.CheckHealth).
func healthHandler(checker healthChecker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if err := checker.CheckHealth(time.Now()); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"status": "unhealthy",
				"error":  err.Error(),
			})
			return
		}

		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
}
