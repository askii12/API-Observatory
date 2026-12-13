package httptransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/domain"
)

// fakeKeyRepo authenticates keys from a map of hash to key.
type fakeKeyRepo struct {
	byHash    map[string]domain.APIKey
	authErr   error
	created   []domain.APIKey
	createErr error
	deleteErr error
	deleted   []string
	lookups   int // Authenticate calls
}

func (f *fakeKeyRepo) Create(_ context.Context, key *domain.APIKey, keyHash string) error {
	if f.createErr != nil {
		return f.createErr
	}
	key.ID = "11111111-1111-1111-1111-111111111111"
	f.created = append(f.created, *key)
	if f.byHash == nil {
		f.byHash = map[string]domain.APIKey{}
	}
	f.byHash[keyHash] = *key
	return nil
}

func (f *fakeKeyRepo) List(context.Context) ([]domain.APIKey, error) {
	return f.created, nil
}

func (f *fakeKeyRepo) Delete(_ context.Context, id string) error {
	f.deleted = append(f.deleted, id)
	return f.deleteErr
}

func (f *fakeKeyRepo) Authenticate(_ context.Context, keyHash string) (*domain.APIKey, error) {
	f.lookups++
	if f.authErr != nil {
		return nil, f.authErr
	}
	key, ok := f.byHash[keyHash]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &key, nil
}

func newKey(t *testing.T, repo *fakeKeyRepo, role domain.Role) string {
	t.Helper()
	secret, prefix, hash := auth.NewKey()
	if repo.byHash == nil {
		repo.byHash = map[string]domain.APIKey{}
	}
	repo.byHash[hash] = domain.APIKey{ID: "key-" + string(role), Role: role, Prefix: prefix}
	return secret
}

func TestRequire(t *testing.T) {
	repo := &fakeKeyRepo{}
	adminKey := newKey(t, repo, domain.RoleAdmin)
	viewerKey := newKey(t, repo, domain.RoleViewer)
	unknownKey, _, _ := auth.NewKey()

	tests := []struct {
		name          string
		required      domain.Role
		authorization string
		wantStatus    int
	}{
		{"no header", domain.RoleViewer, "", http.StatusUnauthorized},
		{"wrong scheme", domain.RoleViewer, "Basic " + viewerKey, http.StatusUnauthorized},
		{"empty token", domain.RoleViewer, "Bearer ", http.StatusUnauthorized},
		{"not a key", domain.RoleViewer, "Bearer secret", http.StatusUnauthorized},
		{"unknown key", domain.RoleViewer, "Bearer " + unknownKey, http.StatusUnauthorized},
		{"viewer reads", domain.RoleViewer, "Bearer " + viewerKey, http.StatusOK},
		{"scheme is case-insensitive", domain.RoleViewer, "bearer " + viewerKey, http.StatusOK},
		{"viewer cannot write", domain.RoleAdmin, "Bearer " + viewerKey, http.StatusForbidden},
		{"admin reads", domain.RoleViewer, "Bearer " + adminKey, http.StatusOK},
		{"admin writes", domain.RoleAdmin, "Bearer " + adminKey, http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			handler := NewAuthenticator(repo, nil).Require(tt.required, func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodGet, "/api/v1/monitors", nil)
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tt.wantStatus, rec.Body)
			}
			if called != (tt.wantStatus == http.StatusOK) {
				t.Errorf("handler called = %v", called)
			}
			if tt.wantStatus == http.StatusUnauthorized && !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
				t.Errorf("WWW-Authenticate = %q", rec.Header().Get("WWW-Authenticate"))
			}
		})
	}
}

func TestRequireLookupFailureIs500(t *testing.T) {
	repo := &fakeKeyRepo{authErr: errors.New("connection refused")}
	key, _, _ := auth.NewKey()
	handler := NewAuthenticator(repo, nil).Require(domain.RoleViewer, func(http.ResponseWriter, *http.Request) {
		t.Error("handler called")
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/monitors", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// The request log names the key, never the secret.
func TestRequestLogCarriesKeyIDNotSecret(t *testing.T) {
	repo := &fakeKeyRepo{}
	key := newKey(t, repo, domain.RoleViewer)

	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	handler := RequestLogger(logger, NewAuthenticator(repo, nil).Require(domain.RoleViewer, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/monitors", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	handler.ServeHTTP(httptest.NewRecorder(), req)

	var record map[string]any
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
		t.Fatalf("log record: %v; %s", err, logs.String())
	}
	if record["api_key_id"] != "key-viewer" {
		t.Errorf("api_key_id = %v, want key-viewer", record["api_key_id"])
	}
	if strings.Contains(logs.String(), key) {
		t.Error("log contains the API key")
	}

	// Unauthenticated requests carry no key attribute.
	logs.Reset()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/monitors", nil))
	if strings.Contains(logs.String(), "api_key_id") {
		t.Errorf("unauthenticated record has api_key_id: %s", logs.String())
	}
}
