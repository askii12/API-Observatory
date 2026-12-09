package httptransport

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newJSONLogger returns a debug-level JSON logger and a function decoding
// everything logged so far, one map per record.
func newJSONLogger(t *testing.T) (*slog.Logger, func() []map[string]any) {
	t.Helper()

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	return logger, func() []map[string]any {
		var records []map[string]any

		decoder := json.NewDecoder(&buf)
		for decoder.More() {
			var record map[string]any
			if err := decoder.Decode(&record); err != nil {
				t.Fatalf("decode log record: %v", err)
			}
			records = append(records, record)
		}

		return records
	}
}

func findRecord(records []map[string]any, msg string) map[string]any {
	for _, record := range records {
		if record["msg"] == msg {
			return record
		}
	}

	return nil
}

func TestRequestLoggerLogsCompletedRequest(t *testing.T) {
	logger, logs := newJSONLogger(t)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/monitors/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("hello"))
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/monitors/abc?token=secret", nil)
	rec := httptest.NewRecorder()

	RequestLogger(logger, mux).ServeHTTP(rec, req)

	record := findRecord(logs(), "http request")
	if record == nil {
		t.Fatal("no http request record logged")
	}

	want := map[string]any{
		"level":  "INFO",
		"method": "GET",
		"path":   "/api/v1/monitors/abc",
		"route":  "GET /api/v1/monitors/{id}",
		"status": float64(http.StatusTeapot),
		"bytes":  float64(len("hello")),
	}
	for key, value := range want {
		if record[key] != value {
			t.Errorf("record[%q] = %v, want %v", key, record[key], value)
		}
	}

	if _, ok := record["duration_ms"]; !ok {
		t.Error("record has no duration_ms")
	}

	if strings.Contains(record["path"].(string), "secret") {
		t.Error("query string must not be logged")
	}
}

func TestRequestLoggerDefaultsStatusToOK(t *testing.T) {
	logger, logs := newJSONLogger(t)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok")) // No explicit WriteHeader.
	})

	RequestLogger(logger, handler).ServeHTTP(
		httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/", nil),
	)

	if got := findRecord(logs(), "http request")["status"]; got != float64(http.StatusOK) {
		t.Fatalf("status = %v, want 200", got)
	}
}

func TestRequestLoggerRequestID(t *testing.T) {
	tests := []struct {
		name     string
		incoming string
		reuse    bool
	}{
		{name: "generated when missing", incoming: "", reuse: false},
		{name: "reused when valid", incoming: "client-req.42_A", reuse: true},
		{name: "replaced when unsafe", incoming: "bad id\nwith newline", reuse: false},
		{name: "replaced when too long", incoming: strings.Repeat("a", 65), reuse: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger, logs := newJSONLogger(t)

			var fromHandler string
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				LoggerFromContext(r.Context()).Info("inside handler")
				fromHandler = w.Header().Get(RequestIDHeader)
			})

			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.incoming != "" {
				req.Header.Set(RequestIDHeader, tt.incoming)
			}
			rec := httptest.NewRecorder()

			RequestLogger(logger, handler).ServeHTTP(rec, req)

			id := rec.Header().Get(RequestIDHeader)
			if id == "" {
				t.Fatal("response has no request ID header")
			}
			if tt.reuse && id != tt.incoming {
				t.Errorf("request ID = %q, want incoming %q", id, tt.incoming)
			}
			if !tt.reuse && id == tt.incoming {
				t.Errorf("request ID = %q, want a generated one", id)
			}
			if fromHandler != id {
				t.Errorf("handler saw request ID %q, want %q", fromHandler, id)
			}

			records := logs()
			for _, msg := range []string{"inside handler", "http request"} {
				if got := findRecord(records, msg)["request_id"]; got != id {
					t.Errorf("%q record request_id = %v, want %q", msg, got, id)
				}
			}
		})
	}
}

func TestRequestLoggerLogsHealthChecksAtDebug(t *testing.T) {
	logger, logs := newJSONLogger(t)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})

	RequestLogger(logger, handler).ServeHTTP(
		httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/readyz", nil),
	)

	if got := findRecord(logs(), "http request")["level"]; got != "DEBUG" {
		t.Fatalf("health check level = %v, want DEBUG", got)
	}
}

func TestInternalErrorIsLoggedButNotExposed(t *testing.T) {
	logger, logs := newJSONLogger(t)

	repo := &mockMonitorRepository{
		err: errors.New("pq: connection refused to 10.0.0.5"),
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/monitors", nil)
	rec := httptest.NewRecorder()

	RequestLogger(logger, newTestServer(repo)).ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}

	if strings.Contains(rec.Body.String(), "connection refused") {
		t.Errorf("response body leaks the database error: %s", rec.Body.String())
	}

	records := logs()

	errorRecord := findRecord(records, "failed to list monitors")
	if errorRecord == nil {
		t.Fatal("database error was not logged")
	}
	if errorRecord["level"] != "ERROR" {
		t.Errorf("level = %v, want ERROR", errorRecord["level"])
	}
	if errorRecord["error"] != "pq: connection refused to 10.0.0.5" {
		t.Errorf("error = %v, want the repository error", errorRecord["error"])
	}

	accessRecord := findRecord(records, "http request")
	if errorRecord["request_id"] == nil || errorRecord["request_id"] != accessRecord["request_id"] {
		t.Errorf(
			"error and access records must share a request_id, got %v and %v",
			errorRecord["request_id"],
			accessRecord["request_id"],
		)
	}
}
