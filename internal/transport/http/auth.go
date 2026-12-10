package httptransport

import (
	"errors"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/domain"
)

// Authenticator checks API keys and roles (ADR-0006).
type Authenticator struct {
	keys domain.APIKeyRepository
}

func NewAuthenticator(keys domain.APIKeyRepository) *Authenticator {
	return &Authenticator{keys: keys}
}

// Require serves next only for requests with a valid key whose role allows
// role: 401 without a valid key, 403 with a key of a lesser role. Routes
// are registered through it, so each states the role it needs.
func (a *Authenticator) Require(role domain.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secret, ok := bearerToken(r)
		if !ok || !auth.LooksLikeKey(secret) {
			unauthorized(w)
			return
		}

		key, err := a.keys.Authenticate(r.Context(), auth.Hash(secret))
		if errors.Is(err, domain.ErrNotFound) {
			unauthorized(w)
			return
		}
		if err != nil {
			writeInternalError(w, r, "failed to authenticate request", err)
			return
		}

		setAPIKeyID(r.Context(), key.ID)
		trace.SpanFromContext(r.Context()).SetAttributes(
			attribute.String("api_key.id", key.ID),
			attribute.String("api_key.role", string(key.Role)),
		)

		if !key.Role.Allows(role) {
			writeError(w, http.StatusForbidden, "insufficient role")
			return
		}

		next(w, r)
	})
}

// bearerToken returns the credentials of an "Authorization: Bearer" header;
// the scheme is case-insensitive (RFC 9110).
func bearerToken(r *http.Request) (string, bool) {
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="api-observatory"`)
	writeError(w, http.StatusUnauthorized, "authentication required")
}
