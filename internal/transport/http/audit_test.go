package httptransport

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/domain"
)

type fakeAuditRepo struct {
	events []domain.AuditEvent
	err    error
	filter domain.AuditFilter
}

func (f *fakeAuditRepo) Record(_ context.Context, event *domain.AuditEvent) error {
	if f.err != nil {
		return f.err
	}
	event.ID = "99999999-9999-9999-9999-999999999999"
	f.events = append(f.events, *event)
	return nil
}

func (f *fakeAuditRepo) List(_ context.Context, filter domain.AuditFilter) ([]domain.AuditEvent, error) {
	f.filter = filter
	return f.events, f.err
}

const auditKeyID = "77777777-7777-7777-7777-777777777777"

// auditedMonitorServer serves the monitor routes behind the real request
// logger and authenticator, as cmd/api does, with an admin key named "ops".
func auditedMonitorServer(t *testing.T, audit *fakeAuditRepo) (http.Handler, string, *Auditor) {
	t.Helper()
	secret, prefix, hash := auth.NewKey()
	keys := &fakeKeyRepo{byHash: map[string]domain.APIKey{
		hash: {ID: auditKeyID, Name: "ops", Role: domain.RoleAdmin, Prefix: prefix},
	}}
	authn := NewAuthenticator(keys, nil)
	auditor := NewAuditor(audit, nil)
	handler := NewMonitorHandler(&mockMonitorRepository{}, auditor)

	mux := http.NewServeMux()
	mux.Handle("POST /api/v1/monitors", authn.Require(domain.RoleAdmin, handler.Create))
	mux.Handle("PUT /api/v1/monitors/{id}", authn.Require(domain.RoleAdmin, handler.Update))
	mux.Handle("DELETE /api/v1/monitors/{id}", authn.Require(domain.RoleAdmin, handler.Delete))
	return RequestLogger(slog.New(slog.DiscardHandler), mux), secret, auditor
}

func authorized(t *testing.T, server http.Handler, secret, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	return rec
}

const auditMonitorBody = `{"name":"API","url":"https://api.example.com","interval_seconds":60,"timeout_ms":5000,"enabled":true}`

func TestAuditMonitorChanges(t *testing.T) {
	audit := &fakeAuditRepo{}
	server, secret, _ := auditedMonitorServer(t, audit)
	const id = "495535e8-22f5-424b-9d70-dcffff7bf17f"

	created := authorized(t, server, secret, http.MethodPost, "/api/v1/monitors", auditMonitorBody)
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", created.Code, created.Body)
	}
	updated := authorized(t, server, secret, http.MethodPut, "/api/v1/monitors/"+id,
		`{"name":"API","url":"https://api.example.com/health?token=s3cret","interval_seconds":60,"timeout_ms":5000,"enabled":false}`)
	if updated.Code != http.StatusOK {
		t.Fatalf("update = %d %s", updated.Code, updated.Body)
	}
	if rec := authorized(t, server, secret, http.MethodDelete, "/api/v1/monitors/"+id, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}

	if len(audit.events) != 3 {
		t.Fatalf("events = %+v, want 3", audit.events)
	}
	for i, want := range []struct {
		action string
		fields []string
	}{
		{"monitor.create", nil},
		{"monitor.update", []string{"enabled", "url"}},
		{"monitor.delete", nil},
	} {
		e := audit.events[i]
		if e.Action != want.action || e.TargetType != domain.AuditTargetMonitor || e.TargetID != id || e.TargetName != "API" {
			t.Errorf("event %d = %+v, want %s on monitor %s named API", i, e, want.action, id)
		}
		if !slices.Equal(e.Fields, want.fields) {
			t.Errorf("event %d fields = %v, want %v", i, e.Fields, want.fields)
		}
		if e.Actor != domain.AuditActorAPIKey || e.ActorKeyID == nil || *e.ActorKeyID != auditKeyID ||
			e.ActorKeyName == nil || *e.ActorKeyName != "ops" {
			t.Errorf("event %d actor = %s %v %v", i, e.Actor, e.ActorKeyID, e.ActorKeyName)
		}
		if e.OccurredAt.IsZero() || e.OccurredAt.Location() != time.UTC {
			t.Errorf("event %d occurred_at = %v", i, e.OccurredAt)
		}
	}
	if e := audit.events[1]; e.RequestID == nil || *e.RequestID != updated.Header().Get(RequestIDHeader) {
		t.Errorf("update request_id = %v, want %q", e.RequestID, updated.Header().Get(RequestIDHeader))
	}
	// Names only: nothing of the URL is stored.
	for _, e := range audit.events {
		for _, field := range e.Fields {
			if strings.Contains(field, "token") || strings.Contains(field, "example") {
				t.Errorf("event fields contain a value: %v", e.Fields)
			}
		}
	}
}

func TestAuditUpdateWithoutChanges(t *testing.T) {
	audit := &fakeAuditRepo{}
	server, secret, _ := auditedMonitorServer(t, audit)
	authorized(t, server, secret, http.MethodPost, "/api/v1/monitors", auditMonitorBody)
	rec := authorized(t, server, secret, http.MethodPut, "/api/v1/monitors/495535e8-22f5-424b-9d70-dcffff7bf17f", auditMonitorBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d", rec.Code)
	}
	if len(audit.events) != 2 || audit.events[1].Fields == nil || len(audit.events[1].Fields) != 0 {
		t.Errorf("events = %+v, want an update with no fields", audit.events)
	}
}

func TestAuditSkipsRefusedChanges(t *testing.T) {
	audit := &fakeAuditRepo{}
	server, secret, _ := auditedMonitorServer(t, audit)

	authorized(t, server, secret, http.MethodPost, "/api/v1/monitors", `{"name":""}`)
	authorized(t, server, secret, http.MethodDelete, "/api/v1/monitors/495535e8-22f5-424b-9d70-dcffff7bf17f", "")
	authorized(t, server, "obs_wrong", http.MethodPost, "/api/v1/monitors", auditMonitorBody)

	if len(audit.events) != 0 {
		t.Errorf("events = %+v, want none for refused requests", audit.events)
	}
}

func TestAuditWriteFailureKeepsResponse(t *testing.T) {
	audit := &fakeAuditRepo{err: errors.New("database is down")}
	server, secret, auditor := auditedMonitorServer(t, audit)

	if rec := authorized(t, server, secret, http.MethodPost, "/api/v1/monitors", auditMonitorBody); rec.Code != http.StatusCreated {
		t.Errorf("create = %d, want 201: the change was made", rec.Code)
	}
	if got := testutil.ToFloat64(auditor.failures); got != 1 {
		t.Errorf("audit write failures = %v, want 1", got)
	}
}

func TestAuditWithoutKeyIsAFailure(t *testing.T) {
	audit := &fakeAuditRepo{}
	auditor := NewAuditor(audit, nil)
	auditor.created(httptest.NewRequest(http.MethodPost, "/", nil), domain.AuditTargetMonitor, "id", "name")

	if len(audit.events) != 0 || testutil.ToFloat64(auditor.failures) != 1 {
		t.Errorf("events = %v, failures = %v; want none written and one failure", audit.events, testutil.ToFloat64(auditor.failures))
	}
}

func TestNilAuditorRecordsNothing(t *testing.T) {
	var auditor *Auditor
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	auditor.created(req, domain.AuditTargetMonitor, "id", "name")
	auditor.updated(req, domain.AuditTargetMonitor, "id", "name", domain.Monitor{}, domain.Monitor{Name: "x"})
	auditor.deleted(req, domain.AuditTargetMonitor, "id", "name")
}

func TestAuditUpdateAddsExtraFields(t *testing.T) {
	audit := &fakeAuditRepo{}
	auditor := NewAuditor(audit, nil)
	key := &domain.APIKey{ID: auditKeyID, Name: "ops"}
	req := httptest.NewRequest(http.MethodPut, "/", nil)
	req = req.WithContext(context.WithValue(req.Context(), apiKeyContextKey{}, key))

	url := "https://hooks.example.com/a"
	before := domain.NotificationChannel{Name: "ops", URL: &url, Secret: "old"}
	after := domain.NotificationChannel{Name: "ops", URL: &url, Secret: "new", Enabled: true}
	auditor.updated(req, domain.AuditTargetNotificationChannel, "id", "ops", before, after, "secret")

	if len(audit.events) != 1 || !slices.Equal(audit.events[0].Fields, []string{"enabled", "secret"}) {
		t.Errorf("events = %+v, want fields enabled and secret", audit.events)
	}
	if audit.events[0].RequestID != nil {
		t.Errorf("request_id = %v, want nil without the request logger", *audit.events[0].RequestID)
	}
}

func TestChangedFields(t *testing.T) {
	at := time.Date(2026, 12, 20, 10, 0, 0, 123456789, time.UTC)
	before := domain.MaintenanceWindow{
		ID: "a", Title: "Deploy", StartsAt: at, EndsAt: at.Add(time.Hour),
		MonitorIDs: []string{"m1"}, State: domain.MaintenanceUpcoming, CreatedAt: at,
	}
	after := before
	// The same instants as stored by PostgreSQL: another zone, microseconds.
	after.StartsAt = at.In(time.FixedZone("UTC+3", 3*3600)).Truncate(time.Microsecond)
	after.EndsAt = at.Add(time.Hour).Truncate(time.Microsecond)
	after.State = domain.MaintenanceActive
	after.UpdatedAt = at.Add(time.Minute)

	fields, err := changedFields(before, after)
	if err != nil || len(fields) != 0 {
		t.Errorf("changedFields() = %v, %v; want nothing changed", fields, err)
	}

	after.Title = "Deploy v2"
	after.EndsAt = at.Add(2 * time.Hour)
	after.MonitorIDs = []string{"m1", "m2"}
	fields, err = changedFields(before, after)
	if err != nil || !slices.Equal(fields, []string{"ends_at", "monitor_ids", "title"}) {
		t.Errorf("changedFields() = %v, %v", fields, err)
	}
}

func TestDeleteAPIKeyRecordsItsName(t *testing.T) {
	keys := &fakeKeyRepo{created: []domain.APIKey{{ID: "22222222-2222-2222-2222-222222222222", Name: "ci"}}}
	audit := &fakeAuditRepo{}
	h := NewAPIKeyHandler(keys, NewAuditor(audit, nil))

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/api-keys/22222222-2222-2222-2222-222222222222", nil)
	req.SetPathValue("id", "22222222-2222-2222-2222-222222222222")
	req = req.WithContext(context.WithValue(req.Context(), apiKeyContextKey{}, &domain.APIKey{ID: auditKeyID, Name: "ops"}))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	if rec.Code != http.StatusNoContent || len(audit.events) != 1 {
		t.Fatalf("delete = %d, events = %+v", rec.Code, audit.events)
	}
	if e := audit.events[0]; e.Action != "api_key.delete" || e.TargetName != "ci" {
		t.Errorf("event = %+v", e)
	}

	keys.deleteErr = domain.ErrLastAdminKey
	h.Delete(httptest.NewRecorder(), req)
	if len(audit.events) != 1 {
		t.Errorf("refused delete recorded: %+v", audit.events)
	}
}

func TestListAuditEvents(t *testing.T) {
	audit := &fakeAuditRepo{events: []domain.AuditEvent{{ID: "e1", Action: "monitor.create", Fields: []string{}}}}
	h := NewAuditHandler(audit)

	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet,
		"/api/v1/audit-events?target_type=monitor&target_id=495535e8-22f5-424b-9d70-dcffff7bf17f&action=monitor.update&since=2026-12-01T00:00:00Z&until=2026-12-20T00:00:00Z", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"limit":50`) {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	f := audit.filter
	if f.TargetType != domain.AuditTargetMonitor || f.TargetID == "" || f.Action != "monitor.update" ||
		f.Since == nil || f.Until == nil || f.Limit != 50 || f.Offset != 0 {
		t.Errorf("filter = %+v", f)
	}

	for _, query := range []string{
		"target_type=probe_result",
		"action=incident.update",
		"target_id=42",
		"actor_key_id=x",
		"action=api_key.update",
		"since=yesterday",
		"limit=201",
	} {
		rec := httptest.NewRecorder()
		h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/audit-events?"+query, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", query, rec.Code)
		}
	}
}

// asAuditKey serves next as an authenticated admin key named "ops".
func asAuditKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := &domain.APIKey{ID: auditKeyID, Name: "ops", Role: domain.RoleAdmin}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), apiKeyContextKey{}, key)))
	})
}

func TestAuditMaintenanceUpdateIgnoresMonitorOrder(t *testing.T) {
	starts := maintenanceNow.Add(time.Hour)
	repo := &fakeMaintenanceRepo{windows: map[string]domain.MaintenanceWindow{testWindowID: {
		ID: testWindowID, Title: "Deploy", StartsAt: starts, EndsAt: starts.Add(time.Hour),
		MonitorIDs: []string{testMonitorIDA, testMonitorIDB},
	}}}
	audit := &fakeAuditRepo{}
	h := NewMaintenanceHandler(repo, NewAuditor(audit, nil))
	h.now = func() time.Time { return maintenanceNow }
	mux := http.NewServeMux()
	mux.HandleFunc("PUT "+maintenancePath+"/{id}", h.Update)
	mux.HandleFunc("DELETE "+maintenancePath+"/{id}", h.Delete)

	body := maintenanceBody("Deploy v2", starts.Format(time.RFC3339), starts.Add(time.Hour).Format(time.RFC3339), testMonitorIDB, testMonitorIDA)
	rec := httptest.NewRecorder()
	asAuditKey(mux).ServeHTTP(rec, httptest.NewRequest(http.MethodPut, maintenancePath+"/"+testWindowID, strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	asAuditKey(mux).ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, maintenancePath+"/"+testWindowID, nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}

	if len(audit.events) != 2 {
		t.Fatalf("events = %+v", audit.events)
	}
	if e := audit.events[0]; e.Action != "maintenance_window.update" || !slices.Equal(e.Fields, []string{"title"}) || e.TargetName != "Deploy v2" {
		t.Errorf("update event = %+v, want only the title changed", e)
	}
	if e := audit.events[1]; e.Action != "maintenance_window.delete" || e.TargetName != "Deploy" {
		t.Errorf("delete event = %+v, want the stored title", e)
	}
}

func TestAuditChannelUpdateListsNewSecret(t *testing.T) {
	repo := &mockChannelRepository{channels: existingChannels()}
	audit := &fakeAuditRepo{}
	handler := NewNotificationChannelHandler(repo, nil, NewAuditor(audit, nil))
	path := "/api/v1/notification-channels/" + testChannelID

	for _, body := range []string{
		`{"name": "ops", "url": "https://hooks.example.com/ops", "enabled": true}`,
		`{"name": "ops", "url": "https://hooks.example.com/ops", "enabled": true, "secret": "fedcba9876543210"}`,
	} {
		req := httptest.NewRequest(http.MethodPut, path, strings.NewReader(body))
		req.SetPathValue("id", testChannelID)
		rec := httptest.NewRecorder()
		asAuditKey(http.HandlerFunc(handler.Update)).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("update = %d %s", rec.Code, rec.Body)
		}
	}

	if len(audit.events) != 2 || len(audit.events[0].Fields) != 0 || !slices.Equal(audit.events[1].Fields, []string{"secret"}) {
		t.Errorf("events = %+v; want no fields, then secret", audit.events)
	}
}
