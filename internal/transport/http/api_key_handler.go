package httptransport

import (
	"errors"
	"net/http"
	"strings"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/domain"
)

type APIKeyHandler struct {
	repo domain.APIKeyRepository
}

func NewAPIKeyHandler(repo domain.APIKeyRepository) *APIKeyHandler {
	return &APIKeyHandler{repo: repo}
}

type createAPIKeyRequest struct {
	Name string      `json:"name"`
	Role domain.Role `json:"role"`
}

// createdAPIKey is the only response that contains the key itself.
type createdAPIKey struct {
	domain.APIKey
	Key string `json:"key"`
}

func (h *APIKeyHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req createAPIKeyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 120 || !req.Role.Valid() {
		writeError(w, http.StatusBadRequest, "invalid API key fields")
		return
	}

	secret, prefix, hash := auth.NewKey()
	key := domain.APIKey{Name: name, Role: req.Role, Prefix: prefix}
	if err := h.repo.Create(r.Context(), &key, hash); err != nil {
		writeInternalError(w, r, "failed to create API key", err)
		return
	}

	// Never cached: the key is shown once.
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, createdAPIKey{APIKey: key, Key: secret})
}

func (h *APIKeyHandler) List(w http.ResponseWriter, r *http.Request) {
	keys, err := h.repo.List(r.Context())
	if err != nil {
		writeInternalError(w, r, "failed to list API keys", err)
		return
	}
	writeJSON(w, http.StatusOK, keys)
}

func (h *APIKeyHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid API key ID")
		return
	}

	err := h.repo.Delete(r.Context(), id)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "API key not found")
	case errors.Is(err, domain.ErrLastAdminKey):
		writeError(w, http.StatusConflict, domain.ErrLastAdminKey.Error())
	case err != nil:
		writeInternalError(w, r, "failed to delete API key", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
