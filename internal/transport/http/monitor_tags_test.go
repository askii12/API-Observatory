package httptransport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestCreateMonitorTagsAndGroup(t *testing.T) {
	repo := &mockMonitorRepository{}
	rec, m := doJSON(t, newTestServer(repo), http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com"}`)
	if rec.Code != http.StatusCreated || m.Tags == nil || len(m.Tags) != 0 || m.StatusGroup != nil {
		t.Errorf("defaults: status = %d, tags = %#v, group = %v", rec.Code, m.Tags, m.StatusGroup)
	}

	rec, m = doJSON(t, newTestServer(repo), http.MethodPost, "/api/v1/monitors",
		`{"name": "API", "url": "https://example.com", "tags": ["team:payments", "env:prod"], "status_group": "  API  "}`)
	if rec.Code != http.StatusCreated || !slices.Equal(m.Tags, []string{"env:prod", "team:payments"}) || m.StatusGroup == nil || *m.StatusGroup != "API" {
		t.Errorf("status = %d, tags = %v, group = %v", rec.Code, m.Tags, m.StatusGroup)
	}
}

func TestMonitorRejectsInvalidLabels(t *testing.T) {
	for name, extra := range map[string]string{
		"upper case": `"tags": ["Prod"]`,
		"duplicate":  `"tags": ["prod", "prod"]`,
		"too many":   `"tags": ["a","b","c","d","e","f","g","h","i","j","k"]`,
		"not a list": `"tags": "prod"`,
		"long group": `"status_group": "` + strings.Repeat("g", domain.MaxStatusGroupLength+1) + `"`,
	} {
		rec, _ := doJSON(t, newTestServer(&mockMonitorRepository{}), http.MethodPost, "/api/v1/monitors",
			`{"name": "API", "url": "https://example.com", `+extra+`}`)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rec.Code)
		}
	}
}

func TestUpdateMonitorLabels(t *testing.T) {
	repo := &mockMonitorRepository{}
	server := newTestServer(repo)
	doJSON(t, server, http.MethodPost, "/api/v1/monitors",
		`{"name": "API", "url": "https://example.com", "tags": ["env:prod"], "status_group": "API"}`)
	base := `"name": "API", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true`

	steps := []struct {
		extra string
		tags  []string
		group string // "" for none
	}{
		{``, []string{"env:prod"}, "API"},
		{`, "tags": ["tier-1", "env:prod"]`, []string{"env:prod", "tier-1"}, "API"},
		{`, "status_group": " "`, []string{"env:prod", "tier-1"}, ""},
		{`, "tags": null, "status_group": "Web"`, []string{}, "Web"},
	}
	for i, step := range steps {
		rec, _ := doJSON(t, server, http.MethodPut, requestMonitorPath, `{`+base+step.extra+`}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("step %d: status = %d: %s", i, rec.Code, rec.Body)
		}
		got := repo.monitors[0]
		group := ""
		if got.StatusGroup != nil {
			group = *got.StatusGroup
		}
		if !slices.Equal(got.Tags, step.tags) || got.Tags == nil || group != step.group {
			t.Errorf("step %d: tags = %#v, group = %q; want %v, %q", i, got.Tags, group, step.tags, step.group)
		}
	}
}

func TestListMonitorsByTag(t *testing.T) {
	repo := &mockMonitorRepository{monitors: []domain.Monitor{
		{ID: "a", Name: "a", Tags: []string{"env:prod", "team:payments"}},
		{ID: "b", Name: "b", Tags: []string{"env:prod"}},
		{ID: "c", Name: "c", Tags: []string{}},
	}}
	server := newTestServer(repo)

	for query, want := range map[string]string{
		"":                                "a,b,c",
		"?tag=env:prod":                   "a,b",
		"?tag=env:prod&tag=team:payments": "a",
		"?tag=missing":                    "",
	} {
		rec := doGet(t, server, "/api/v1/monitors"+query)
		var names []string
		for _, m := range decodeMonitors(t, rec) {
			names = append(names, m.Name)
		}
		if rec.Code != http.StatusOK || strings.Join(names, ",") != want {
			t.Errorf("%q: status = %d, names = %v, want %s", query, rec.Code, names, want)
		}
	}

	tooMany := "/api/v1/monitors?" + strings.Repeat("tag=a&", domain.MaxTagFilters+1)
	for _, path := range []string{"/api/v1/monitors?tag=Prod", "/api/v1/monitors?tag=", tooMany} {
		if rec := doGet(t, server, path); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", path, rec.Code)
		}
	}

	rec := doGet(t, server, "/api/v1/monitor-tags")
	if want := `[{"tag":"env:prod","monitors":2},{"tag":"team:payments","monitors":1}]`; strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("tags = %s, want %s", rec.Body, want)
	}
}

func TestAuditMonitorLabelChanges(t *testing.T) {
	audit := &fakeAuditRepo{}
	server, secret, _ := auditedMonitorServer(t, audit)
	authorized(t, server, secret, http.MethodPost, "/api/v1/monitors", `{"name":"API","url":"https://api.example.com"}`)
	authorized(t, server, secret, http.MethodPut, requestMonitorPath,
		`{"name":"API","url":"https://api.example.com","interval_seconds":60,"timeout_ms":5000,"enabled":true,"tags":["env:prod"],"status_group":"API"}`)
	if len(audit.events) != 2 || !slices.Equal(audit.events[1].Fields, []string{"status_group", "tags"}) {
		t.Errorf("events = %+v", audit.events)
	}
}

func doGet(t *testing.T, server http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func decodeMonitors(t *testing.T, rec *httptest.ResponseRecorder) []domain.Monitor {
	t.Helper()
	var monitors []domain.Monitor
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &monitors); err != nil {
			t.Fatal(err)
		}
	}
	return monitors
}
