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
	opts := &slog.HandlerOptions{
		Level:       cfg.Level,
		ReplaceAttr: formatDuration,
	}

	if cfg.Format == config.LogFormatJSON {
		return slog.New(slog.NewJSONHandler(w, opts))
	}

	return slog.New(slog.NewTextHandler(w, opts))
}

// formatDuration writes time.Duration values as Go duration strings ("15s").
// The JSON handler would otherwise encode them as integer nanoseconds
// (15000000000), which is hard to read; the text handler already uses the
// string form, so both formats now agree. Metrics that dashboards aggregate,
// such as the access log's duration_ms, are logged as plain numbers instead.
func formatDuration(_ []string, a slog.Attr) slog.Attr {
	if a.Value.Kind() == slog.KindDuration {
		a.Value = slog.StringValue(a.Value.Duration().String())
	}
	return a
}
