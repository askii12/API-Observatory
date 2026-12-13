package httptransport

import (
	"net/http"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestMonitorPublicFields(t *testing.T) {
	server := newTestServer(&mockMonitorRepository{})

	rec, monitor := doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com"}`)
	if rec.Code != http.StatusCreated || monitor.Public || monitor.PublicName != nil {
		t.Fatalf("default: %d, public %v, public_name %v; want 201, false, null", rec.Code, monitor.Public, monitor.PublicName)
	}
	rec, monitor = doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com", "public": true, "public_name": "  Payments  "}`)
	if rec.Code != http.StatusCreated || !monitor.Public || monitor.PublicName == nil || *monitor.PublicName != "Payments" {
		t.Fatalf("given: %d, public %v, public_name %v", rec.Code, monitor.Public, monitor.PublicName)
	}
	rec, monitor = doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com", "public_name": " "}`)
	if rec.Code != http.StatusCreated || monitor.PublicName != nil {
		t.Errorf("blank: %d, public_name %v; want null", rec.Code, monitor.PublicName)
	}

	// The limit counts characters, not bytes.
	if rec, _ := doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com", "public_name": "`+strings.Repeat("я", domain.MaxPublicNameLength)+`"}`); rec.Code != http.StatusCreated {
		t.Errorf("100 characters: status = %d, want 201", rec.Code)
	}
	for _, body := range []string{`"public_name": "` + strings.Repeat("a", domain.MaxPublicNameLength+1) + `"`, `"public_name": 1`, `"public": "yes"`} {
		if rec, _ := doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com", `+body+`}`); rec.Code != http.StatusBadRequest {
			t.Errorf("%.40s: status = %d, want 400", body, rec.Code)
		}
	}
}

func TestUpdateMonitorPublicFields(t *testing.T) {
	name := "Payments"
	repo := &mockMonitorRepository{monitors: []domain.Monitor{{
		ID: alertTestMonitorID, Name: "API", URL: "https://example.com", IntervalSeconds: 60, TimeoutMs: 5000,
		Enabled: true, AlertsEnabled: true, FailureThreshold: 3, RecoveryThreshold: 1, Public: true, PublicName: &name,
	}}}
	server := newTestServer(repo)
	path := "/api/v1/monitors/" + alertTestMonitorID
	const base = `"name": "API", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true`

	// Omitted keeps them, even when every other optional field is given.
	_, monitor := doJSON(t, server, http.MethodPut, path, `{`+base+`, "alerts_enabled": true, "failure_threshold": 3, "recovery_threshold": 1, "slo_target": null}`)
	if !monitor.Public || monitor.PublicName == nil || *monitor.PublicName != "Payments" {
		t.Errorf("omitted: public %v, public_name %v; want kept", monitor.Public, monitor.PublicName)
	}

	_, monitor = doJSON(t, server, http.MethodPut, path, `{`+base+`, "public": false, "public_name": null}`)
	if monitor.Public || monitor.PublicName != nil {
		t.Errorf("cleared: public %v, public_name %v", monitor.Public, monitor.PublicName)
	}

	if rec, _ := doJSON(t, server, http.MethodPut, path, `{`+base+`, "public_name": "`+strings.Repeat("a", 101)+`"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("too long: status = %d, want 400", rec.Code)
	}
}
