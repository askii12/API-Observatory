package httptransport

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"testing"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/domain"
)

const ackIncidentID = "11111111-2222-3333-4444-555555555555"

// ackServer serves the acknowledge route as cmd/api does: admin keys only,
// audited. It has an admin key "ops" and a viewer key.
func ackServer(t *testing.T, incidents *mockIncidentRepository, audit *fakeAuditRepo) (server http.Handler, admin, viewer string) {
	t.Helper()
	admin, adminPrefix, adminHash := auth.NewKey()
	viewer, viewerPrefix, viewerHash := auth.NewKey()
	keys := &fakeKeyRepo{byHash: map[string]domain.APIKey{
		adminHash:  {ID: auditKeyID, Name: "ops", Role: domain.RoleAdmin, Prefix: adminPrefix},
		viewerHash: {ID: "88888888-8888-8888-8888-888888888888", Name: "dash", Role: domain.RoleViewer, Prefix: viewerPrefix},
	}}
	monitors := &mockMonitorRepository{monitors: []domain.Monitor{{ID: "m1", Name: "payments"}}}
	handler := NewIncidentHandler(monitors, incidents, NewAuditor(audit, nil))
	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/incidents/{id}/acknowledge", NewAuthenticator(keys, nil).Require(domain.RoleAdmin, handler.Acknowledge))
	return RequestLogger(slog.New(slog.DiscardHandler), mux), admin, viewer
}

func TestAcknowledgeIncident(t *testing.T) {
	incidents := &mockIncidentRepository{acked: &domain.Incident{ID: ackIncidentID, MonitorID: "m1", Kind: domain.IncidentKindDown}}
	audit := &fakeAuditRepo{}
	server, admin, viewer := ackServer(t, incidents, audit)
	path := "/api/v1/incidents/" + ackIncidentID + "/acknowledge"

	if rec := authorized(t, server, viewer, http.MethodPost, path, ""); rec.Code != http.StatusForbidden {
		t.Errorf("viewer: status = %d, want 403", rec.Code)
	}

	rec := authorized(t, server, admin, http.MethodPost, path, "")
	var got domain.Incident
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if got.AcknowledgedAt == nil || got.AcknowledgedBy == nil || *got.AcknowledgedBy != (domain.IncidentAcknowledger{KeyID: auditKeyID, Name: "ops"}) {
		t.Errorf("incident = %+v", got)
	}

	// Again: unchanged, and not audited twice.
	if rec := authorized(t, server, admin, http.MethodPost, path, ""); rec.Code != http.StatusOK {
		t.Errorf("second: status = %d", rec.Code)
	}
	if len(audit.events) != 1 {
		t.Fatalf("events = %+v, want one", audit.events)
	}
	e := audit.events[0]
	if e.Action != "incident.acknowledge" || e.TargetType != domain.AuditTargetIncident || e.TargetID != ackIncidentID ||
		e.TargetName != "payments (down)" || !slices.Equal(e.Fields, nil) && len(e.Fields) != 0 {
		t.Errorf("event = %+v", e)
	}
}

func TestAcknowledgeIncidentErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		path   string
		ackErr error
		want   int
	}{
		"invalid ID": {"/api/v1/incidents/x/acknowledge", nil, http.StatusBadRequest},
		"missing":    {"/api/v1/incidents/" + ackIncidentID + "/acknowledge", nil, http.StatusNotFound},
		"resolved":   {"/api/v1/incidents/" + ackIncidentID + "/acknowledge", domain.ErrIncidentResolved, http.StatusConflict},
		"failure":    {"/api/v1/incidents/" + ackIncidentID + "/acknowledge", errors.New("db down"), http.StatusInternalServerError},
	} {
		audit := &fakeAuditRepo{}
		server, admin, _ := ackServer(t, &mockIncidentRepository{ackErr: tc.ackErr}, audit)
		if rec := authorized(t, server, admin, http.MethodPost, tc.path, ""); rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, tc.want)
		}
		if len(audit.events) != 0 {
			t.Errorf("%s: audited %+v", name, audit.events)
		}
	}
}

func TestMonitorReminderMinutes(t *testing.T) {
	repo := &mockMonitorRepository{}
	server := newTestServer(repo)
	if _, m := doJSON(t, server, http.MethodPost, "/api/v1/monitors", `{"name": "API", "url": "https://example.com"}`); m.ReminderMinutes != 0 {
		t.Errorf("default = %d, want 0", m.ReminderMinutes)
	}
	base := `"name": "API", "url": "https://example.com", "interval_seconds": 60, "timeout_ms": 5000, "enabled": true`
	for _, step := range []struct {
		extra string
		code  int
		want  int
	}{
		{`, "reminder_minutes": 15`, http.StatusOK, 15},
		{``, http.StatusOK, 15}, // omitted keeps it
		{`, "reminder_minutes": 1440`, http.StatusOK, 1440},
		{`, "reminder_minutes": 0`, http.StatusOK, 0},
		{`, "reminder_minutes": 14`, http.StatusBadRequest, 0},
		{`, "reminder_minutes": 1441`, http.StatusBadRequest, 0},
		{`, "reminder_minutes": -1`, http.StatusBadRequest, 0},
	} {
		rec, _ := doJSON(t, server, http.MethodPut, requestMonitorPath, `{`+base+step.extra+`}`)
		if rec.Code != step.code || repo.monitors[0].ReminderMinutes != step.want {
			t.Errorf("%q: status = %d, stored = %d; want %d, %d", step.extra, rec.Code, repo.monitors[0].ReminderMinutes, step.code, step.want)
		}
	}
}
