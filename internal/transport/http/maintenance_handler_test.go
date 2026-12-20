package httptransport

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

const (
	testWindowID    = "3c1f8a52-6d2e-4b7a-9f10-8e2d4c6b1a90"
	testMonitorIDA  = "11111111-2222-4333-8444-555555555555"
	testMonitorIDB  = "66666666-7777-4888-9999-aaaaaaaaaaaa"
	maintenancePath = "/api/v1/maintenance-windows"
)

var maintenanceNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

type fakeMaintenanceRepo struct {
	windows map[string]domain.MaintenanceWindow
	saved   *domain.MaintenanceWindow
	filter  domain.MaintenanceFilter
	err     error
}

func (f *fakeMaintenanceRepo) Create(_ context.Context, w *domain.MaintenanceWindow) error {
	if f.err != nil {
		return f.err
	}
	w.ID = testWindowID
	f.saved = w
	return nil
}

func (f *fakeMaintenanceRepo) List(_ context.Context, filter domain.MaintenanceFilter) ([]domain.MaintenanceWindow, error) {
	f.filter = filter
	windows := make([]domain.MaintenanceWindow, 0, len(f.windows))
	for _, w := range f.windows {
		windows = append(windows, w)
	}
	return windows, f.err
}

func (f *fakeMaintenanceRepo) GetByID(_ context.Context, id string) (*domain.MaintenanceWindow, error) {
	w, ok := f.windows[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &w, nil
}

func (f *fakeMaintenanceRepo) Update(_ context.Context, w *domain.MaintenanceWindow) error {
	if f.err != nil {
		return f.err
	}
	f.saved = w
	return nil
}

func (f *fakeMaintenanceRepo) Delete(_ context.Context, id string) error {
	if _, ok := f.windows[id]; !ok {
		return domain.ErrNotFound
	}
	delete(f.windows, id)
	return nil
}

func newTestMaintenanceHandler(repo *fakeMaintenanceRepo) *MaintenanceHandler {
	h := NewMaintenanceHandler(repo, nil)
	h.now = func() time.Time { return maintenanceNow }
	return h
}

func serveMaintenance(h *MaintenanceHandler, method, target, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+maintenancePath, h.List)
	mux.HandleFunc("POST "+maintenancePath, h.Create)
	mux.HandleFunc("GET "+maintenancePath+"/{id}", h.Get)
	mux.HandleFunc("PUT "+maintenancePath+"/{id}", h.Update)
	mux.HandleFunc("DELETE "+maintenancePath+"/{id}", h.Delete)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
	return rec
}

func maintenanceBody(title, starts, ends string, monitors ...string) string {
	ids, _ := json.Marshal(monitors)
	return `{"title":"` + title + `","starts_at":"` + starts + `","ends_at":"` + ends + `","monitor_ids":` + string(ids) + `}`
}

func TestMaintenanceCreate(t *testing.T) {
	repo := &fakeMaintenanceRepo{}
	h := newTestMaintenanceHandler(repo)

	// Started already: maintenance declared from now on. Times are stored in
	// UTC, duplicate monitors dropped.
	rec := serveMaintenance(h, http.MethodPost, maintenancePath,
		maintenanceBody("  DB upgrade ", "2026-12-14T13:30:00+02:00", "2026-12-14T14:00:00Z", testMonitorIDA, testMonitorIDA, testMonitorIDB))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got domain.MaintenanceWindow
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != testWindowID || got.Title != "DB upgrade" || got.State != domain.MaintenanceActive ||
		!got.StartsAt.Equal(time.Date(2026, 12, 14, 11, 30, 0, 0, time.UTC)) || len(got.MonitorIDs) != 2 {
		t.Errorf("window = %+v", got)
	}
	if repo.saved.StartsAt.Location() != time.UTC {
		t.Errorf("starts_at stored in %v", repo.saved.StartsAt.Location())
	}
}

func TestMaintenanceCreateValidation(t *testing.T) {
	cases := map[string]string{
		"invalid JSON":      `{`,
		"no title":          maintenanceBody(" ", "2026-12-14T13:00:00Z", "2026-12-14T14:00:00Z", testMonitorIDA),
		"long title":        maintenanceBody(strings.Repeat("я", 101), "2026-12-14T13:00:00Z", "2026-12-14T14:00:00Z", testMonitorIDA),
		"no times":          `{"title":"x","monitor_ids":["` + testMonitorIDA + `"]}`,
		"end before start":  maintenanceBody("x", "2026-12-14T14:00:00Z", "2026-12-14T13:00:00Z", testMonitorIDA),
		"longer than 7days": maintenanceBody("x", "2026-12-14T13:00:00Z", "2026-12-21T13:00:01Z", testMonitorIDA),
		"ended":             maintenanceBody("x", "2026-12-14T10:00:00Z", "2026-12-14T11:00:00Z", testMonitorIDA),
		"no monitors":       maintenanceBody("x", "2026-12-14T13:00:00Z", "2026-12-14T14:00:00Z"),
		"bad monitor ID":    maintenanceBody("x", "2026-12-14T13:00:00Z", "2026-12-14T14:00:00Z", "not-a-uuid"),
	}
	for name, body := range cases {
		repo := &fakeMaintenanceRepo{}
		rec := serveMaintenance(newTestMaintenanceHandler(repo), http.MethodPost, maintenancePath, body)
		if rec.Code != http.StatusBadRequest || repo.saved != nil {
			t.Errorf("%s: status %d, saved %v", name, rec.Code, repo.saved)
		}
	}

	// Exactly 7 days is allowed.
	rec := serveMaintenance(newTestMaintenanceHandler(&fakeMaintenanceRepo{}), http.MethodPost, maintenancePath,
		maintenanceBody("x", "2026-12-14T13:00:00Z", "2026-12-21T13:00:00Z", testMonitorIDA))
	if rec.Code != http.StatusCreated {
		t.Errorf("7 days: status %d: %s", rec.Code, rec.Body)
	}

	// A monitor that does not exist.
	repo := &fakeMaintenanceRepo{err: domain.ErrUnknownMonitor}
	rec = serveMaintenance(newTestMaintenanceHandler(repo), http.MethodPost, maintenancePath,
		maintenanceBody("x", "2026-12-14T13:00:00Z", "2026-12-14T14:00:00Z", testMonitorIDA))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unknown monitor: status %d", rec.Code)
	}
}

func TestMaintenanceUpdate(t *testing.T) {
	window := func(starts, ends time.Time) domain.MaintenanceWindow {
		return domain.MaintenanceWindow{ID: testWindowID, Title: "x", StartsAt: starts, EndsAt: ends, MonitorIDs: []string{testMonitorIDA}}
	}
	body := maintenanceBody("Shorter", "2026-12-14T11:00:00Z", "2026-12-14T12:00:00Z", testMonitorIDB)

	// Ending an active window now.
	repo := &fakeMaintenanceRepo{windows: map[string]domain.MaintenanceWindow{
		testWindowID: window(maintenanceNow.Add(-time.Hour), maintenanceNow.Add(time.Hour)),
	}}
	rec := serveMaintenance(newTestMaintenanceHandler(repo), http.MethodPut, maintenancePath+"/"+testWindowID, body)
	if rec.Code != http.StatusOK || repo.saved.ID != testWindowID || repo.saved.Title != "Shorter" || repo.saved.MonitorIDs[0] != testMonitorIDB {
		t.Fatalf("status %d, saved %+v: %s", rec.Code, repo.saved, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"state":"ended"`) {
		t.Errorf("body = %s, want state ended", rec.Body)
	}

	// An ended window cannot change.
	repo = &fakeMaintenanceRepo{windows: map[string]domain.MaintenanceWindow{
		testWindowID: window(maintenanceNow.Add(-2*time.Hour), maintenanceNow.Add(-time.Hour)),
	}}
	rec = serveMaintenance(newTestMaintenanceHandler(repo), http.MethodPut, maintenancePath+"/"+testWindowID, body)
	if rec.Code != http.StatusConflict || repo.saved != nil {
		t.Errorf("ended: status %d", rec.Code)
	}

	rec = serveMaintenance(newTestMaintenanceHandler(&fakeMaintenanceRepo{}), http.MethodPut, maintenancePath+"/"+testWindowID, body)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown: status %d", rec.Code)
	}
}

func TestMaintenanceListGetDelete(t *testing.T) {
	repo := &fakeMaintenanceRepo{windows: map[string]domain.MaintenanceWindow{
		testWindowID: {ID: testWindowID, Title: "x", StartsAt: maintenanceNow.Add(time.Hour), EndsAt: maintenanceNow.Add(2 * time.Hour)},
	}}
	h := newTestMaintenanceHandler(repo)

	rec := serveMaintenance(h, http.MethodGet, maintenancePath+"?state=past&monitor_id="+testMonitorIDA+"&limit=5", "")
	if rec.Code != http.StatusOK || repo.filter.State != domain.MaintenanceEnded || repo.filter.MonitorID != testMonitorIDA ||
		repo.filter.Limit != 5 || !repo.filter.Now.Equal(maintenanceNow) {
		t.Fatalf("status %d, filter %+v", rec.Code, repo.filter)
	}
	if !strings.Contains(rec.Body.String(), `"state":"upcoming"`) {
		t.Errorf("body = %s", rec.Body)
	}
	for _, query := range []string{"?state=soon", "?monitor_id=x"} {
		if rec := serveMaintenance(h, http.MethodGet, maintenancePath+query, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", query, rec.Code)
		}
	}

	if rec := serveMaintenance(h, http.MethodGet, maintenancePath+"/"+testWindowID, ""); rec.Code != http.StatusOK {
		t.Errorf("get: status %d", rec.Code)
	}
	if rec := serveMaintenance(h, http.MethodGet, maintenancePath+"/nope", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("get invalid ID: status %d", rec.Code)
	}
	if rec := serveMaintenance(h, http.MethodDelete, maintenancePath+"/"+testWindowID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete: status %d", rec.Code)
	}
	if rec := serveMaintenance(h, http.MethodDelete, maintenancePath+"/"+testWindowID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete again: status %d", rec.Code)
	}
}
