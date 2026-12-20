package httptransport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

const alertTestMonitorID = "495535e8-22f5-424b-9d70-dcffff7bf17f"

func doJSON(t *testing.T, server http.Handler, method, path, body string) (*httptest.ResponseRecorder, domain.Monitor) {
	t.Helper()

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))

	var monitor domain.Monitor
	if rec.Code == http.StatusOK || rec.Code == http.StatusCreated {
		if err := json.NewDecoder(rec.Body).Decode(&monitor); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	}
	return rec, monitor
}

func TestCreateMonitorAlertDefaults(t *testing.T) {
	server := newTestServer(&mockMonitorRepository{})

	rec, monitor := doJSON(t, server, http.MethodPost, "/api/v1/monitors",
		`{"name": "API", "url": "https://example.com"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body)
	}

	if !monitor.AlertsEnabled || monitor.FailureThreshold != 3 || monitor.RecoveryThreshold != 1 {
		t.Errorf("alerts = %v %d/%d, want enabled 3/1", monitor.AlertsEnabled, monitor.FailureThreshold, monitor.RecoveryThreshold)
	}
	if monitor.TLSExpiryDays != 14 {
		t.Errorf("tls_expiry_days = %d, want 14", monitor.TLSExpiryDays)
	}
}

func TestCreateMonitorAlertFields(t *testing.T) {
	server := newTestServer(&mockMonitorRepository{})

	rec, monitor := doJSON(t, server, http.MethodPost, "/api/v1/monitors",
		`{"name": "API", "url": "https://example.com", "alerts_enabled": false, "failure_threshold": 5, "recovery_threshold": 2}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body)
	}

	if monitor.AlertsEnabled || monitor.FailureThreshold != 5 || monitor.RecoveryThreshold != 2 {
		t.Errorf("alerts = %v %d/%d, want disabled 5/2", monitor.AlertsEnabled, monitor.FailureThreshold, monitor.RecoveryThreshold)
	}
}

func TestMonitorRejectsInvalidThresholds(t *testing.T) {
	existing := domain.Monitor{
		ID: alertTestMonitorID, Name: "API", URL: "https://example.com",
		IntervalSeconds: 60, TimeoutMs: 5000, Enabled: true,
		AlertsEnabled: true, FailureThreshold: 3, RecoveryThreshold: 1,
	}

	for _, field := range []string{
		`"failure_threshold": 0`,
		`"failure_threshold": 101`,
		`"recovery_threshold": 0`,
		`"recovery_threshold": -1`,
		`"tls_expiry_days": -1`,
		`"tls_expiry_days": 366`,
	} {
		t.Run(field, func(t *testing.T) {
			server := newTestServer(&mockMonitorRepository{monitors: []domain.Monitor{existing}})

			rec, _ := doJSON(t, server, http.MethodPost, "/api/v1/monitors",
				`{"name": "API", "url": "https://example.com", `+field+`}`)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("create: status = %d, want 400", rec.Code)
			}

			rec, _ = doJSON(t, server, http.MethodPut, "/api/v1/monitors/"+alertTestMonitorID,
				`{"name": "API", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true, `+field+`}`)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("update: status = %d, want 400", rec.Code)
			}
		})
	}
}

// A client that predates alerting sends PUT without the alert fields; the
// monitor keeps its alert settings instead of losing them.
func TestUpdateMonitorKeepsOmittedAlertFields(t *testing.T) {
	repo := &mockMonitorRepository{monitors: []domain.Monitor{{
		ID: alertTestMonitorID, Name: "API", URL: "https://example.com",
		IntervalSeconds: 60, TimeoutMs: 5000, Enabled: true,
		AlertsEnabled: false, FailureThreshold: 7, RecoveryThreshold: 4, TLSExpiryDays: 30,
	}}}
	server := newTestServer(repo)

	rec, monitor := doJSON(t, server, http.MethodPut, "/api/v1/monitors/"+alertTestMonitorID,
		`{"name": "API v2", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true, "failure_threshold": 2}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}

	if monitor.AlertsEnabled || monitor.FailureThreshold != 2 || monitor.RecoveryThreshold != 4 {
		t.Errorf("alerts = %v %d/%d, want disabled, 2 (given) / 4 (kept)",
			monitor.AlertsEnabled, monitor.FailureThreshold, monitor.RecoveryThreshold)
	}
	if monitor.TLSExpiryDays != 30 {
		t.Errorf("tls_expiry_days = %d, want 30 (kept)", monitor.TLSExpiryDays)
	}
}

func TestMonitorTLSExpiryDays(t *testing.T) {
	repo := &mockMonitorRepository{monitors: []domain.Monitor{{
		ID: alertTestMonitorID, Name: "API", URL: "https://example.com",
		IntervalSeconds: 60, TimeoutMs: 5000, Enabled: true,
		AlertsEnabled: true, FailureThreshold: 3, RecoveryThreshold: 1, TLSExpiryDays: 14,
	}}}
	server := newTestServer(repo)

	rec, monitor := doJSON(t, server, http.MethodPost, "/api/v1/monitors",
		`{"name": "API", "url": "https://example.com", "tls_expiry_days": 0}`)
	if rec.Code != http.StatusCreated || monitor.TLSExpiryDays != 0 {
		t.Errorf("create with 0: %d, tls_expiry_days = %d", rec.Code, monitor.TLSExpiryDays)
	}

	rec, monitor = doJSON(t, server, http.MethodPut, "/api/v1/monitors/"+alertTestMonitorID,
		`{"name": "API", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true, "tls_expiry_days": 365}`)
	if rec.Code != http.StatusOK || monitor.TLSExpiryDays != 365 {
		t.Errorf("update to 365: %d, tls_expiry_days = %d", rec.Code, monitor.TLSExpiryDays)
	}
}
