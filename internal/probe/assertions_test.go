package probe

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestHTTPProbeAssertions(t *testing.T) {
	text := func(s string) *string { return &s }
	big := strings.Repeat("x", maxResponseBodyBytes)

	for _, c := range []struct {
		name     string
		status   int
		body     string
		expected []int
		contains *string
		wantOK   bool
		wantErr  string
	}{
		{name: "default accepts 3xx", status: http.StatusFound, wantOK: true},
		{name: "default rejects 4xx", status: http.StatusUnauthorized, wantErr: "unexpected HTTP status code: 401"},
		{name: "expected 401", status: http.StatusUnauthorized, expected: []int{401}, wantOK: true},
		{name: "expected 200 or 204", status: http.StatusOK, expected: []int{200, 204}, wantOK: true},
		{name: "expected list rejects a 2xx", status: http.StatusCreated, expected: []int{200, 204},
			wantErr: "unexpected HTTP status code: 201 (expected 200, 204)"},
		{name: "body contains", status: http.StatusOK, body: `{"status":"ok","db":"up"}`, contains: text(`"status":"ok"`), wantOK: true},
		{name: "case-sensitive", status: http.StatusOK, body: `{"status":"OK"}`, contains: text(`"status":"ok"`),
			wantErr: "response body does not contain the expected text"},
		{name: "status is checked first", status: http.StatusServiceUnavailable, body: "ok", contains: text("ok"),
			wantErr: "unexpected HTTP status code: 503"},
		{name: "only the first 64 KiB", status: http.StatusOK, body: big + "needle", contains: text("needle"),
			wantErr: "response body does not contain the expected text"},
		{name: "text at the end of 64 KiB", status: http.StatusOK, body: big[:len(big)-6] + "needle", contains: text("needle"), wantOK: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			probe, target, _, _ := newTestProbe(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}))
			result := probe.Check(context.Background(), domain.Monitor{
				ID: "m", URL: target, TimeoutMs: 5000,
				ExpectedStatusCodes: c.expected, BodyContains: c.contains,
			})

			if (result.Status == domain.ProbeStatusSuccess) != c.wantOK {
				t.Fatalf("status = %s, error = %v", result.Status, result.ErrorMessage)
			}
			if result.StatusCode == nil || *result.StatusCode != c.status {
				t.Errorf("status_code = %v, want %d", result.StatusCode, c.status)
			}
			if c.wantErr != "" && (result.ErrorMessage == nil || *result.ErrorMessage != c.wantErr) {
				t.Errorf("error = %v, want %q", result.ErrorMessage, c.wantErr)
			}
			if result.ErrorMessage != nil && c.contains != nil && strings.Contains(*result.ErrorMessage, *c.contains) {
				t.Errorf("error %q quotes the expected text", *result.ErrorMessage)
			}
		})
	}
}

// A body cut off by the server fails the body check with the read error,
// never with the body.
func TestHTTPProbeBodyReadError(t *testing.T) {
	probe, target, _, _ := newTestProbe(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "secret-token partial")
	}))
	needle := "complete"
	result := probe.Check(context.Background(), domain.Monitor{ID: "m", URL: target, TimeoutMs: 5000, BodyContains: &needle})

	if result.Status != domain.ProbeStatusFailure || result.ErrorMessage == nil ||
		!strings.HasPrefix(*result.ErrorMessage, "read response body: ") ||
		strings.Contains(*result.ErrorMessage, "secret-token") || strings.Contains(*result.ErrorMessage, "example.com") {
		t.Errorf("result = %+v, error = %v", result, result.ErrorMessage)
	}
}
