package httptransport

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/domain"
)

func TestCreateAPIKey(t *testing.T) {
	repo := &fakeKeyRepo{}
	h := NewAPIKeyHandler(repo, nil)

	rec := httptest.NewRecorder()
	h.Create(rec, httptest.NewRequest(http.MethodPost, "/api/v1/api-keys", strings.NewReader(`{"name":" ci ","role":"viewer"}`)))

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}

	var body struct {
		ID, Name, Role, Prefix, Key string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Name != "ci" || body.Role != "viewer" || !auth.LooksLikeKey(body.Key) || !strings.HasPrefix(body.Key, "obs_"+body.Prefix) {
		t.Fatalf("response = %+v", body)
	}

	// The returned key is the one stored, by hash.
	if got, err := repo.Authenticate(t.Context(), auth.Hash(body.Key)); err != nil || got.Role != domain.RoleViewer {
		t.Errorf("created key does not authenticate: %+v, %v", got, err)
	}
}

func TestCreateAPIKeyValidation(t *testing.T) {
	for _, body := range []string{
		`{"name":"","role":"admin"}`,
		`{"name":"   ","role":"admin"}`,
		`{"name":"` + strings.Repeat("x", 121) + `","role":"admin"}`,
		`{"name":"ci","role":"owner"}`,
		`{"name":"ci"}`,
		`{"name":"ci","role":"admin","key":"obs_chosen"}`,
		`not json`,
	} {
		repo := &fakeKeyRepo{}
		rec := httptest.NewRecorder()
		NewAPIKeyHandler(repo, nil).Create(rec, httptest.NewRequest(http.MethodPost, "/api/v1/api-keys", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest || len(repo.created) != 0 {
			t.Errorf("body %s: status = %d, created %d; want 400 and nothing created", body, rec.Code, len(repo.created))
		}
	}
}

func TestListAPIKeysHasNoSecrets(t *testing.T) {
	repo := &fakeKeyRepo{}
	h := NewAPIKeyHandler(repo, nil)
	created := httptest.NewRecorder()
	h.Create(created, httptest.NewRequest(http.MethodPost, "/api/v1/api-keys", strings.NewReader(`{"name":"ci","role":"admin"}`)))
	var withKey struct{ Key string }
	_ = json.Unmarshal(created.Body.Bytes(), &withKey)

	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/api-keys", nil))

	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), withKey.Key) || strings.Contains(rec.Body.String(), `"key"`) {
		t.Errorf("List() = %d %s; want 200 without the key", rec.Code, rec.Body)
	}
}

func TestDeleteAPIKey(t *testing.T) {
	const id = "22222222-2222-2222-2222-222222222222"
	tests := []struct {
		name       string
		id         string
		repoErr    error
		wantStatus int
	}{
		{"deleted", id, nil, http.StatusNoContent},
		{"invalid id", "nope", nil, http.StatusBadRequest},
		{"not found", id, domain.ErrNotFound, http.StatusNotFound},
		{"last admin", id, domain.ErrLastAdminKey, http.StatusConflict},
		{"database error", id, errors.New("boom"), http.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeKeyRepo{deleteErr: tt.repoErr}
			req := httptest.NewRequest(http.MethodDelete, "/api/v1/api-keys/"+tt.id, nil)
			req.SetPathValue("id", tt.id)
			rec := httptest.NewRecorder()
			NewAPIKeyHandler(repo, nil).Delete(rec, req)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d; body %s", rec.Code, tt.wantStatus, rec.Body)
			}
		})
	}
}
