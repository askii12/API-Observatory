package probe

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestHTTPProbeMethodAndHeaders(t *testing.T) {
	var got *http.Request
	probe, target, _, _ := newTestProbe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		if r.Header.Get("Authorization") != "Bearer s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))

	monitor := domain.Monitor{
		ID: "m1", URL: target, TimeoutMs: 2000, Method: domain.MethodHead,
		Headers: []domain.RequestHeader{
			{Name: "Authorization", Value: "Bearer s3cret"},
			{Name: "User-Agent", Value: "custom/1"},
			{Name: "Accept", Value: "application/json"},
		},
	}
	result := probe.Check(context.Background(), monitor)
	if result.Status != domain.ProbeStatusSuccess {
		t.Fatalf("result = %+v", result)
	}
	if got.Method != http.MethodHead || got.Header.Get("User-Agent") != "custom/1" ||
		got.Header.Get("Accept") != "application/json" || got.Header.Get("Accept-Encoding") != "identity" {
		t.Errorf("request = %s %v", got.Method, got.Header)
	}

	// Without the credential the check fails, and the error has no value.
	monitor.Method, monitor.Headers = "", []domain.RequestHeader{{Name: "Authorization", Value: "Bearer wrong"}}
	result = probe.Check(context.Background(), monitor)
	if result.Status != domain.ProbeStatusFailure || result.ErrorMessage == nil ||
		strings.Contains(*result.ErrorMessage, "wrong") || got.Method != http.MethodGet ||
		got.Header.Get("User-Agent") != "API-Observatory/1.0" {
		t.Errorf("result = %+v, request = %s %v", result, got.Method, got.Header)
	}
}
