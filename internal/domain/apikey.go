package domain

import (
	"context"
	"errors"
	"time"
)

type Role string

const (
	RoleAdmin  Role = "admin"
	RoleViewer Role = "viewer"
)

func (r Role) Valid() bool {
	return r == RoleAdmin || r == RoleViewer
}

// Allows reports whether a key with role r may use an endpoint that
// requires role required: admin may do everything a viewer may.
func (r Role) Allows(required Role) bool {
	return r == RoleAdmin || r == required
}

// ErrLastAdminKey is returned when deleting the only admin key, which would
// leave nobody able to manage the service through the API.
var ErrLastAdminKey = errors.New("cannot delete the last admin key")

// APIKey describes a key without its secret, which is never stored
// (ADR-0006).
type APIKey struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Role       Role       `json:"role"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

type APIKeyRepository interface {
	// Create stores a key by its hash.
	Create(ctx context.Context, key *APIKey, keyHash string) error
	List(ctx context.Context) ([]APIKey, error)
	// Delete revokes a key; ErrLastAdminKey if it is the only admin key.
	Delete(ctx context.Context, id string) error
	// Authenticate returns the key with that hash, or ErrNotFound.
	Authenticate(ctx context.Context, keyHash string) (*APIKey, error)
}
