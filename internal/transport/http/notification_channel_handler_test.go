package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

const testChannelID = "7d0c6a7e-5b1f-4c8e-9a51-2f3c4d5e6f70"

type mockChannelRepository struct {
	channels map[string]domain.NotificationChannel
	saved    *domain.NotificationChannel // last Create or Update argument
	err      error
}

func (m *mockChannelRepository) Create(_ context.Context, channel *domain.NotificationChannel) error {
	if m.err != nil {
		return m.err
	}
	channel.ID = testChannelID
	m.saved = channel
	return nil
}

func (m *mockChannelRepository) List(context.Context) ([]domain.NotificationChannel, error) {
	channels := make([]domain.NotificationChannel, 0, len(m.channels))
	for _, channel := range m.channels {
		channels = append(channels, channel)
	}
	return channels, m.err
}

func (m *mockChannelRepository) GetByID(_ context.Context, id string) (*domain.NotificationChannel, error) {
	if m.err != nil {
		return nil, m.err
	}
	channel, ok := m.channels[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &channel, nil
}

func (m *mockChannelRepository) Update(_ context.Context, channel *domain.NotificationChannel) error {
	if m.err != nil {
		return m.err
	}
	if _, ok := m.channels[channel.ID]; !ok {
		return domain.ErrNotFound
	}
	m.saved = channel
	return nil
}

func (m *mockChannelRepository) Delete(_ context.Context, id string) error {
	if m.err != nil {
		return m.err
	}
	if _, ok := m.channels[id]; !ok {
		return domain.ErrNotFound
	}
	delete(m.channels, id)
	return nil
}

func newChannelServer(repo *mockChannelRepository) http.Handler {
	return newChannelServerWithTester(repo, nil)
}

func newChannelServerWithTester(repo *mockChannelRepository, tester ChannelTester) http.Handler {
	handler := NewNotificationChannelHandler(repo, tester, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/notification-channels", handler.List)
	mux.HandleFunc("POST /api/v1/notification-channels", handler.Create)
	mux.HandleFunc("GET /api/v1/notification-channels/{id}", handler.Get)
	mux.HandleFunc("PUT /api/v1/notification-channels/{id}", handler.Update)
	mux.HandleFunc("DELETE /api/v1/notification-channels/{id}", handler.Delete)
	mux.HandleFunc("POST /api/v1/notification-channels/{id}/test", handler.Test)
	return mux
}

func serveChannel(server http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

func existingChannels() map[string]domain.NotificationChannel {
	return map[string]domain.NotificationChannel{testChannelID: {
		ID: testChannelID, Name: "ops", Type: domain.ChannelTypeWebhook,
		URL: new("https://hooks.example.com/ops"), Secret: "stored-secret-value", Enabled: true, Tags: []string{"team:ops"},
	}}
}

func TestCreateChannel(t *testing.T) {
	repo := &mockChannelRepository{}
	rec := serveChannel(newChannelServer(repo), http.MethodPost, "/api/v1/notification-channels",
		`{"name": " ops ", "url": "https://hooks.example.com/ops", "secret": "0123456789abcdef"}`)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", rec.Code, rec.Body)
	}
	if repo.saved.Name != "ops" || repo.saved.Type != domain.ChannelTypeWebhook || !repo.saved.Enabled || repo.saved.Secret != "0123456789abcdef" {
		t.Errorf("saved = %+v, want trimmed name, webhook, enabled, the secret", repo.saved)
	}
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "0123456789abcdef") {
		t.Errorf("response exposes the secret: %s", rec.Body)
	}
}

func TestCreateChannelRejectsInvalidFields(t *testing.T) {
	valid := map[string]any{"name": "ops", "url": "https://hooks.example.com", "secret": "0123456789abcdef"}

	tests := map[string]func(map[string]any){
		"no name":        func(b map[string]any) { b["name"] = "  " },
		"long name":      func(b map[string]any) { b["name"] = strings.Repeat("n", 121) },
		"bad url":        func(b map[string]any) { b["url"] = "ftp://hooks.example.com" },
		"unknown type":   func(b map[string]any) { b["type"] = "sms" },
		"no secret":      func(b map[string]any) { delete(b, "secret") },
		"short secret":   func(b map[string]any) { b["secret"] = "short" },
		"long secret":    func(b map[string]any) { b["secret"] = strings.Repeat("s", 257) },
		"unknown field":  func(b map[string]any) { b["routing"] = "all" },
		"secret as null": func(b map[string]any) { b["secret"] = nil },
		"bad tag":        func(b map[string]any) { b["tags"] = []string{"Team Payments"} },
		"too many tags":  func(b map[string]any) { b["tags"] = []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"} },
		"duplicate tags": func(b map[string]any) { b["tags"] = []string{"a", "a"} },
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			body := map[string]any{}
			for k, v := range valid {
				body[k] = v
			}
			mutate(body)
			raw, _ := json.Marshal(body)

			repo := &mockChannelRepository{}
			rec := serveChannel(newChannelServer(repo), http.MethodPost, "/api/v1/notification-channels", string(raw))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", rec.Code)
			}
			if repo.saved != nil {
				t.Error("an invalid channel was saved")
			}
		})
	}
}

func TestUpdateChannelSecretIsOptional(t *testing.T) {
	repo := &mockChannelRepository{channels: existingChannels()}
	rec := serveChannel(newChannelServer(repo), http.MethodPut, "/api/v1/notification-channels/"+testChannelID,
		`{"name": "ops", "url": "https://hooks.example.com/v2", "enabled": false}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if repo.saved.Secret != "" || repo.saved.Enabled || *repo.saved.URL != "https://hooks.example.com/v2" {
		t.Errorf("saved = %+v, want empty secret (keep), disabled, new URL", repo.saved)
	}
}

func TestChannelNotFoundAndInvalidID(t *testing.T) {
	missing := "/api/v1/notification-channels/00000000-0000-0000-0000-000000000000"
	update := `{"name": "ops", "url": "https://hooks.example.com", "enabled": true}`

	tests := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, missing, "", http.StatusNotFound},
		{http.MethodPut, missing, update, http.StatusNotFound},
		{http.MethodDelete, missing, "", http.StatusNotFound},
		{http.MethodGet, "/api/v1/notification-channels/nope", "", http.StatusBadRequest},
		{http.MethodPut, "/api/v1/notification-channels/nope", update, http.StatusBadRequest},
		{http.MethodDelete, "/api/v1/notification-channels/nope", "", http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			rec := serveChannel(newChannelServer(&mockChannelRepository{channels: existingChannels()}), tt.method, tt.path, tt.body)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestGetListDeleteChannel(t *testing.T) {
	repo := &mockChannelRepository{channels: existingChannels()}
	server := newChannelServer(repo)

	for _, path := range []string{"/api/v1/notification-channels", "/api/v1/notification-channels/" + testChannelID} {
		rec := serveChannel(server, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "stored-secret-value") {
			t.Errorf("GET %s exposes the secret: %s", path, rec.Body)
		}
	}

	if rec := serveChannel(server, http.MethodDelete, "/api/v1/notification-channels/"+testChannelID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("DELETE: status = %d, want 204", rec.Code)
	}
	if _, ok := repo.channels[testChannelID]; ok {
		t.Error("channel was not deleted")
	}
}

func TestChannelRepositoryErrors(t *testing.T) {
	repo := &mockChannelRepository{channels: existingChannels(), err: errors.New("database unavailable")}
	server := newChannelServer(repo)

	for _, req := range [][3]string{
		{http.MethodGet, "/api/v1/notification-channels", ""},
		{http.MethodPost, "/api/v1/notification-channels", `{"name": "ops", "url": "https://hooks.example.com", "secret": "0123456789abcdef"}`},
		{http.MethodGet, "/api/v1/notification-channels/" + testChannelID, ""},
		{http.MethodDelete, "/api/v1/notification-channels/" + testChannelID, ""},
	} {
		if rec := serveChannel(server, req[0], req[1], req[2]); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s %s: status = %d, want 500", req[0], req[1], rec.Code)
		}
	}
}

// PUT replaces the channel: leaving out enabled must not silently re-enable
// a disabled one.
func TestUpdateChannelRequiresEnabled(t *testing.T) {
	repo := &mockChannelRepository{channels: existingChannels()}
	rec := serveChannel(newChannelServer(repo), http.MethodPut, "/api/v1/notification-channels/"+testChannelID,
		`{"name": "ops", "url": "https://hooks.example.com"}`)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

type fakeTester struct {
	gotID  string
	result domain.ChannelTestResult
	err    error
}

func (f *fakeTester) SendTest(_ context.Context, id string) (domain.ChannelTestResult, error) {
	f.gotID = id
	return f.result, f.err
}

func TestChannelTestEndpoint(t *testing.T) {
	path := "/api/v1/notification-channels/" + testChannelID + "/test"

	tests := []struct {
		name     string
		path     string
		tester   *fakeTester
		want     int
		wantBody string
	}{
		{name: "delivered", path: path, tester: &fakeTester{result: domain.ChannelTestResult{Delivered: true}},
			want: http.StatusOK, wantBody: `{"delivered":true}`},
		{name: "receiver failed", path: path,
			tester: &fakeTester{result: domain.ChannelTestResult{StatusCode: 503, Error: "unexpected HTTP status code: 503"}},
			want:   http.StatusOK, wantBody: `{"delivered":false,"status_code":503,"error":"unexpected HTTP status code: 503"}`},
		{name: "unknown channel", path: path, tester: &fakeTester{err: domain.ErrNotFound}, want: http.StatusNotFound},
		{name: "database error", path: path, tester: &fakeTester{err: errors.New("database unavailable")}, want: http.StatusInternalServerError},
		{name: "invalid ID", path: "/api/v1/notification-channels/nope/test", tester: &fakeTester{}, want: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newChannelServerWithTester(&mockChannelRepository{}, tt.tester)
			rec := serveChannel(server, http.MethodPost, tt.path, "")

			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.want, rec.Body)
			}
			if tt.wantBody != "" && strings.TrimSpace(rec.Body.String()) != tt.wantBody {
				t.Errorf("body = %s, want %s", rec.Body, tt.wantBody)
			}
			if tt.want == http.StatusOK && tt.tester.gotID != testChannelID {
				t.Errorf("tested channel %q", tt.tester.gotID)
			}
		})
	}
}

func TestCreateSlackAndEmailChannels(t *testing.T) {
	repo := &mockChannelRepository{}
	server := newChannelServer(repo)

	rec := serveChannel(server, http.MethodPost, "/api/v1/notification-channels",
		`{"name": "slack", "type": "slack", "url": "https://hooks.slack.com/services/T0/B0/xyz"}`)
	if rec.Code != http.StatusCreated || repo.saved.Type != domain.ChannelTypeSlack || repo.saved.Secret != "" {
		t.Fatalf("slack: %d %s, saved %+v", rec.Code, rec.Body, repo.saved)
	}

	rec = serveChannel(server, http.MethodPost, "/api/v1/notification-channels",
		`{"name": "mail", "type": "email", "recipients": [" ops@example.com ", "dev@example.com"]}`)
	if rec.Code != http.StatusCreated || repo.saved.URL != nil || strings.Join(repo.saved.Recipients, ",") != "ops@example.com,dev@example.com" {
		t.Fatalf("email: %d %s, saved %+v", rec.Code, rec.Body, repo.saved)
	}
	if !strings.Contains(rec.Body.String(), `"recipients":["ops@example.com","dev@example.com"]`) || !strings.Contains(rec.Body.String(), `"url":null`) {
		t.Errorf("email response = %s", rec.Body)
	}

	for name, body := range map[string]string{
		"slack, other host":       `{"name": "s", "type": "slack", "url": "https://hooks.example.com/services/x"}`,
		"slack with secret":       `{"name": "s", "type": "slack", "url": "https://hooks.slack.com/services/x", "secret": "0123456789abcdef"}`,
		"slack with recipients":   `{"name": "s", "type": "slack", "url": "https://hooks.slack.com/services/x", "recipients": ["a@example.com"]}`,
		"email with url":          `{"name": "m", "type": "email", "url": "https://example.com", "recipients": ["a@example.com"]}`,
		"email with secret":       `{"name": "m", "type": "email", "secret": "0123456789abcdef", "recipients": ["a@example.com"]}`,
		"email, no recipients":    `{"name": "m", "type": "email", "recipients": []}`,
		"email, bad address":      `{"name": "m", "type": "email", "recipients": ["Ops <ops@example.com>"]}`,
		"email, duplicate":        `{"name": "m", "type": "email", "recipients": ["a@example.com", "A@example.com"]}`,
		"webhook with recipients": `{"name": "w", "url": "https://hooks.example.com", "secret": "0123456789abcdef", "recipients": ["a@example.com"]}`,
	} {
		if rec := serveChannel(server, http.MethodPost, "/api/v1/notification-channels", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rec.Code)
		}
	}
}

func TestUpdateChannelKeepsType(t *testing.T) {
	repo := &mockChannelRepository{channels: existingChannels()}
	server := newChannelServer(repo)
	path := "/api/v1/notification-channels/" + testChannelID

	rec := serveChannel(server, http.MethodPut, path, `{"name": "ops", "type": "email", "recipients": ["a@example.com"], "enabled": true}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "type cannot change") {
		t.Errorf("type change: %d %s", rec.Code, rec.Body)
	}

	// The type may be omitted or repeated; the stored one applies.
	rec = serveChannel(server, http.MethodPut, path, `{"name": "ops", "url": "https://hooks.example.com/v3", "enabled": false}`)
	if rec.Code != http.StatusOK || repo.saved.Type != domain.ChannelTypeWebhook {
		t.Errorf("omitted type: %d %s", rec.Code, rec.Body)
	}

	rec = serveChannel(server, http.MethodPut, "/api/v1/notification-channels/"+"00000000-0000-0000-0000-000000000000",
		`{"name": "ops", "url": "https://hooks.example.com", "enabled": true}`)
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing channel: %d", rec.Code)
	}
}

func TestChannelTags(t *testing.T) {
	repo := &mockChannelRepository{}
	server := newChannelServer(repo)
	rec := serveChannel(server, http.MethodPost, "/api/v1/notification-channels",
		`{"name": "ops", "url": "https://hooks.example.com/ops", "secret": "0123456789abcdef", "tags": ["team:payments", "env:prod"]}`)
	if rec.Code != http.StatusCreated || !slices.Equal(repo.saved.Tags, []string{"env:prod", "team:payments"}) {
		t.Fatalf("create: status = %d, tags = %v", rec.Code, repo.saved.Tags)
	}
	rec = serveChannel(server, http.MethodPost, "/api/v1/notification-channels",
		`{"name": "all", "url": "https://hooks.example.com/ops", "secret": "0123456789abcdef"}`)
	if rec.Code != http.StatusCreated || repo.saved.Tags == nil || len(repo.saved.Tags) != 0 {
		t.Errorf("no tags: status = %d, tags = %#v, want empty", rec.Code, repo.saved.Tags)
	}

	repo = &mockChannelRepository{channels: existingChannels()}
	server = newChannelServer(repo)
	path := "/api/v1/notification-channels/" + testChannelID
	base := `"name": "ops", "url": "https://hooks.example.com/ops", "enabled": true`
	for _, step := range []struct {
		extra string
		want  []string
	}{
		{``, []string{"team:ops"}}, // omitted keeps them
		{`, "tags": ["team:search"]`, []string{"team:search"}},
		{`, "tags": []`, []string{}},
		{`, "tags": null`, []string{}},
	} {
		rec := serveChannel(server, http.MethodPut, path, `{`+base+step.extra+`}`)
		if rec.Code != http.StatusOK || !slices.Equal(repo.saved.Tags, step.want) || repo.saved.Tags == nil {
			t.Errorf("%q: status = %d, tags = %#v, want %v", step.extra, rec.Code, repo.saved.Tags, step.want)
		}
	}
}
