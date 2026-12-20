package httptransport

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

const requestMonitorPath = "/api/v1/monitors/495535e8-22f5-424b-9d70-dcffff7bf17f"

func storedHeaders(repo *mockMonitorRepository) []domain.RequestHeader {
	return repo.monitors[0].Headers
}

func TestCreateMonitorRequestDefaults(t *testing.T) {
	server := newTestServer(&mockMonitorRepository{})
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/monitors", strings.NewReader(`{"name": "API", "url": "https://example.com"}`)))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"method":"GET","headers":[]`) {
		t.Errorf("status = %d, body = %s; want GET and []", rec.Code, rec.Body)
	}
}

func TestCreateMonitorHeadersAreWriteOnly(t *testing.T) {
	repo := &mockMonitorRepository{}
	server := newTestServer(repo)

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/monitors", strings.NewReader(
		`{"name": "API", "url": "https://example.com", "method": "HEAD", "headers": [{"name": "authorization", "value": "Bearer s3cret"}]}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "s3cret") || !strings.Contains(rec.Body.String(), `"method":"HEAD","headers":[{"name":"Authorization"}]`) {
		t.Errorf("body = %s; want the name only", rec.Body)
	}
	if h := storedHeaders(repo); len(h) != 1 || h[0] != (domain.RequestHeader{Name: "Authorization", Value: "Bearer s3cret"}) {
		t.Errorf("stored = %+v", h)
	}
	// Reads do not expose it either.
	get := httptest.NewRecorder()
	server.ServeHTTP(get, httptest.NewRequest(http.MethodGet, requestMonitorPath, nil))
	if strings.Contains(get.Body.String(), "s3cret") {
		t.Errorf("GET exposes the value: %s", get.Body)
	}
}

func TestUpdateMonitorKeepsHeaderValues(t *testing.T) {
	repo := &mockMonitorRepository{}
	server := newTestServer(repo)
	base := `"name": "API", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true`
	doJSON(t, server, http.MethodPost, "/api/v1/monitors",
		`{"name": "API", "url": "https://example.com", "headers": [{"name": "Authorization", "value": "Bearer a"}, {"name": "X-Tenant", "value": "acme"}]}`)

	steps := []struct {
		body string
		want []domain.RequestHeader
	}{
		// Omitted: all kept.
		{`{` + base + `}`, []domain.RequestHeader{{Name: "Authorization", Value: "Bearer a"}, {Name: "X-Tenant", Value: "acme"}}},
		// Names only keep values; a new header needs one; X-Tenant removed.
		{`{` + base + `, "headers": [{"name": "authorization"}, {"name": "Accept", "value": "application/json"}]}`,
			[]domain.RequestHeader{{Name: "Authorization", Value: "Bearer a"}, {Name: "Accept", Value: "application/json"}}},
		// A new value replaces the stored one.
		{`{` + base + `, "headers": [{"name": "Authorization", "value": "Bearer b"}]}`, []domain.RequestHeader{{Name: "Authorization", Value: "Bearer b"}}},
		// null clears.
		{`{` + base + `, "headers": null}`, []domain.RequestHeader{}},
	}
	for i, step := range steps {
		rec, _ := doJSON(t, server, http.MethodPut, requestMonitorPath, step.body)
		if rec.Code != http.StatusOK {
			t.Fatalf("step %d: status = %d: %s", i, rec.Code, rec.Body)
		}
		if got := storedHeaders(repo); !slices.Equal(got, step.want) {
			t.Errorf("step %d: stored = %+v, want %+v", i, got, step.want)
		}
	}
}

func TestMonitorRejectsInvalidRequestFields(t *testing.T) {
	for name, extra := range map[string]string{
		"post":               `"method": "POST"`,
		"lower-case method":  `"method": "get"`,
		"head with body":     `"method": "HEAD", "body_contains": "ok"`,
		"host header":        `"headers": [{"name": "Host", "value": "evil.example"}]`,
		"accept-encoding":    `"headers": [{"name": "Accept-Encoding", "value": "gzip"}]`,
		"newline in value":   `"headers": [{"name": "X-Key", "value": "a\r\nX-Evil: 1"}]`,
		"duplicate":          `"headers": [{"name": "X-Key", "value": "a"}, {"name": "x-key", "value": "b"}]`,
		"no value on create": `"headers": [{"name": "X-Key"}]`,
	} {
		rec, _ := doJSON(t, newTestServer(&mockMonitorRepository{}), http.MethodPost, "/api/v1/monitors",
			`{"name": "API", "url": "https://example.com", `+extra+`}`)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rec.Code)
		}
	}

	// On update, a name without a value must be a stored header.
	repo := &mockMonitorRepository{}
	server := newTestServer(repo)
	doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com", "body_contains": "ok"}`)
	base := `"name": "API", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true`
	for name, extra := range map[string]string{
		"unknown name":          `"headers": [{"name": "X-Unknown"}]`,
		"head with stored body": `"method": "HEAD"`,
	} {
		if rec, _ := doJSON(t, server, http.MethodPut, requestMonitorPath, `{`+base+`, `+extra+`}`); rec.Code != http.StatusBadRequest {
			t.Errorf("update %s: status = %d, want 400", name, rec.Code)
		}
	}
}

func TestAuditMonitorHeaderValueChange(t *testing.T) {
	audit := &fakeAuditRepo{}
	server, secret, _ := auditedMonitorServer(t, audit)
	authorized(t, server, secret, http.MethodPost, "/api/v1/monitors",
		`{"name":"API","url":"https://api.example.com","headers":[{"name":"Authorization","value":"Bearer a"}]}`)
	base := `"name":"API","url":"https://api.example.com","interval_seconds":60,"timeout_ms":5000,"enabled":true`

	// Same name, new value: invisible in the JSON, listed by hand.
	authorized(t, server, secret, http.MethodPut, requestMonitorPath, `{`+base+`,"headers":[{"name":"Authorization","value":"Bearer b"}]}`)
	// Names only: nothing changed.
	authorized(t, server, secret, http.MethodPut, requestMonitorPath, `{`+base+`,"headers":[{"name":"Authorization"}]}`)

	if len(audit.events) != 3 || !slices.Equal(audit.events[1].Fields, []string{"headers"}) || len(audit.events[2].Fields) != 0 {
		t.Errorf("events = %+v", audit.events)
	}
	for _, e := range audit.events {
		if slices.ContainsFunc(e.Fields, func(f string) bool { return strings.Contains(f, "Bearer") }) {
			t.Errorf("value in fields: %v", e.Fields)
		}
	}
}
