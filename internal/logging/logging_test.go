package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/config"
)

func TestNewJSONFormat(t *testing.T) {
	var buf bytes.Buffer

	logger := New(&buf, config.Log{Level: slog.LevelInfo, Format: config.LogFormatJSON})
	logger.Info("started", "port", 8080)

	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("output %q is not JSON: %v", buf.String(), err)
	}

	if record["msg"] != "started" || record["port"] != float64(8080) {
		t.Fatalf("record = %v, want msg=started port=8080", record)
	}
}

func TestNewTextFormat(t *testing.T) {
	var buf bytes.Buffer

	logger := New(&buf, config.Log{Level: slog.LevelInfo, Format: config.LogFormatText})
	logger.Info("started", "port", 8080)

	if got := buf.String(); !strings.Contains(got, "msg=started port=8080") {
		t.Fatalf("output = %q, want text key=value format", got)
	}
}

func TestNewRespectsLevel(t *testing.T) {
	var buf bytes.Buffer

	logger := New(&buf, config.Log{Level: slog.LevelWarn, Format: config.LogFormatText})
	logger.Info("hidden")
	logger.Warn("visible")

	got := buf.String()
	if strings.Contains(got, "hidden") || !strings.Contains(got, "visible") {
		t.Fatalf("output = %q, want only records at warn level and above", got)
	}
}

func TestNewFormatsDurationsAsStrings(t *testing.T) {
	for _, format := range []string{config.LogFormatJSON, config.LogFormatText} {
		t.Run(format, func(t *testing.T) {
			var buf bytes.Buffer

			logger := New(&buf, config.Log{Level: slog.LevelInfo, Format: format})
			logger.Info("worker started",
				"shutdown_timeout", 30*time.Second,
				slog.Group("lease", "duration", 1500*time.Millisecond),
				"duration_ms", 42,
			)

			out := buf.String()
			for _, want := range []string{"30s", "1.5s"} {
				if !strings.Contains(out, want) {
					t.Errorf("output %q does not contain %q", out, want)
				}
			}
			if strings.Contains(out, "30000000000") {
				t.Errorf("output %q contains a duration in nanoseconds", out)
			}
			if !strings.Contains(out, "duration_ms") || !strings.Contains(out, "42") {
				t.Errorf("output %q lost the numeric field", out)
			}
		})
	}
}

func TestNewKeepsJSONDurationAsString(t *testing.T) {
	var buf bytes.Buffer

	logger := New(&buf, config.Log{Level: slog.LevelInfo, Format: config.LogFormatJSON})
	logger.Info("shutting down", "timeout", 15*time.Second, "duration_ms", 42)

	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("output %q is not JSON: %v", buf.String(), err)
	}

	if record["timeout"] != "15s" {
		t.Errorf("timeout = %#v, want \"15s\"", record["timeout"])
	}
	if record["duration_ms"] != float64(42) {
		t.Errorf("duration_ms = %#v, want the number 42", record["duration_ms"])
	}
}
