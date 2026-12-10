package tracing

import (
	"context"
	"log/slog"
	"time"
)

// flushTimeout bounds exporting the last spans at shutdown, so an
// unreachable collector cannot delay process exit.
const flushTimeout = 5 * time.Second

// Flush calls shutdown (as returned by Setup) with a deadline and logs a
// failure; meant to be deferred by entry points.
func Flush(shutdown func(context.Context) error, logger *slog.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
	defer cancel()

	if err := shutdown(ctx); err != nil {
		logger.Warn("flush traces failed", "error", err)
	}
}
