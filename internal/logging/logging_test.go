package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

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
