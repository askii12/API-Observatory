// Package logging builds the process logger from configuration.
package logging

import (
	"io"
	"log/slog"

	"github.com/askii12/api-observatory/internal/config"
)

// New returns a logger writing to w in the configured format and level.
//
// Use text locally for readability and json in containers, where logs are
// collected and parsed by machines.
func New(w io.Writer, cfg config.Log) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.Level}

	if cfg.Format == config.LogFormatJSON {
		return slog.New(slog.NewJSONHandler(w, opts))
	}

	return slog.New(slog.NewTextHandler(w, opts))
}
