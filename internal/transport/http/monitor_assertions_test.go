package httptransport

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestCreateMonitorAssertionDefaults(t *testing.T) {
	server := newTestServer(&mockMonitorRepository{})

	rec, monitor := doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	// [] decodes to an empty slice, null to nil: the API sends [].
	if monitor.ExpectedStatusCodes == nil || len(monitor.ExpectedStatusCodes) != 0 || monitor.BodyContains != nil {
		t.Errorf("assertions = %v, %v; want [] and null", monitor.ExpectedStatusCodes, monitor.BodyContains)
	}
}

func TestCreateMonitorAssertions(t *testing.T) {
	server := newTestServer(&mockMonitorRepository{})

	rec, monitor := doJSON(t, server, http.MethodPost, "/api/v1/monitors",
		`{"name": "API", "url": "https://example.com", "expected_status_codes": [204, 200, 204], "body_contains": " \"status\":\"ok\""}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if !slices.Equal(monitor.ExpectedStatusCodes, []int{200, 204}) {
		t.Errorf("codes = %v, want sorted and deduplicated [200 204]", monitor.ExpectedStatusCodes)
	}
	if monitor.BodyContains == nil || *monitor.BodyContains != ` "status":"ok"` {
		t.Errorf("body_contains = %v, want kept exactly, leading space included", monitor.BodyContains)
	}
}

func TestMonitorRejectsInvalidAssertions(t *testing.T) {
	existing := domain.Monitor{
		ID: alertTestMonitorID, Name: "API", URL: "https://example.com",
		IntervalSeconds: 60, TimeoutMs: 5000, Enabled: true,
		AlertsEnabled: true, FailureThreshold: 3, RecoveryThreshold: 1, ExpectedStatusCodes: []int{},
	}
	for _, field := range []string{
		`"expected_status_codes": [99]`,
		`"expected_status_codes": [600]`,
		`"expected_status_codes": [100, 101, 102, 103, 200, 201, 202, 203, 204, 205, 206]`,
		`"expected_status_codes": "200"`,
		`"body_contains": ""`,
		`"body_contains": "` + strings.Repeat("a", 257) + `"`,
	} {
		t.Run(field, func(t *testing.T) {
			server := newTestServer(&mockMonitorRepository{monitors: []domain.Monitor{existing}})
			rec, _ := doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com", `+field+`}`)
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

func TestUpdateMonitorAssertions(t *testing.T) {
	ok := "ok"
	repo := &mockMonitorRepository{monitors: []domain.Monitor{{
		ID: alertTestMonitorID, Name: "API", URL: "https://example.com",
		IntervalSeconds: 60, TimeoutMs: 5000, Enabled: true,
		AlertsEnabled: true, FailureThreshold: 3, RecoveryThreshold: 1,
		ExpectedStatusCodes: []int{204}, BodyContains: &ok,
	}}}
	server := newTestServer(repo)
	put := func(extra string) domain.Monitor {
		t.Helper()
		rec, monitor := doJSON(t, server, http.MethodPut, "/api/v1/monitors/"+alertTestMonitorID,
			`{"name": "API", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true`+extra+`}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body)
		}
		return monitor
	}

	// Omitted: kept.
	if m := put(""); !slices.Equal(m.ExpectedStatusCodes, []int{204}) || m.BodyContains == nil || *m.BodyContains != "ok" {
		t.Errorf("omitted = %v, %v", m.ExpectedStatusCodes, m.BodyContains)
	}
	// Cleared with [] and null.
	if m := put(`, "expected_status_codes": [], "body_contains": null`); len(m.ExpectedStatusCodes) != 0 || m.BodyContains != nil {
		t.Errorf("cleared = %v, %v", m.ExpectedStatusCodes, m.BodyContains)
	}
}
