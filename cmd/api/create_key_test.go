package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/domain"
)

type recordingKeyRepo struct {
	domain.APIKeyRepository
	key  domain.APIKey
	hash string
}

func (r *recordingKeyRepo) Create(_ context.Context, key *domain.APIKey, hash string) error {
	key.ID = "33333333-3333-3333-3333-333333333333"
	r.key, r.hash = *key, hash
	return nil
}

func TestCreateKey(t *testing.T) {
	repo := &recordingKeyRepo{}
	var stdout, stderr bytes.Buffer

	if err := createKey(t.Context(), repo, []string{"-name", "ops", "-role", "admin"}, &stdout, &stderr); err != nil {
		t.Fatalf("createKey() error = %v", err)
	}

	secret := strings.TrimSpace(stdout.String())
	if !auth.LooksLikeKey(secret) || auth.Hash(secret) != repo.hash {
		t.Errorf("stdout = %q; want only the key, whose hash is stored", stdout.String())
	}
	if repo.key.Name != "ops" || repo.key.Role != domain.RoleAdmin {
		t.Errorf("stored key = %+v", repo.key)
	}
	if strings.Contains(stderr.String(), secret) || !strings.Contains(stderr.String(), repo.key.ID) {
		t.Errorf("stderr = %q; want the ID without the key", stderr.String())
	}
}

func TestCreateKeyRejectsInvalidFlags(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"-name", "  "},
		{"-name", "ops", "-role", "owner"},
		{"-name", "ops", "extra"},
		{"-unknown"},
	} {
		repo := &recordingKeyRepo{}
		var out bytes.Buffer
		if err := createKey(t.Context(), repo, args, &out, &out); err == nil || repo.hash != "" {
			t.Errorf("args %q: error = %v, stored %v; want an error and nothing stored", args, err, repo.hash != "")
		}
	}
}
