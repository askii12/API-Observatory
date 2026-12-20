package main

import (
	"bytes"
	"context"
	"errors"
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

type recordingAuditRepo struct {
	domain.AuditRepository
	events []domain.AuditEvent
	err    error
}

func (r *recordingAuditRepo) Record(_ context.Context, event *domain.AuditEvent) error {
	r.events = append(r.events, *event)
	return r.err
}

func TestCreateKey(t *testing.T) {
	repo := &recordingKeyRepo{}
	audit := &recordingAuditRepo{}
	var stdout, stderr bytes.Buffer

	if err := createKey(t.Context(), repo, audit, []string{"-name", "ops", "-role", "admin"}, &stdout, &stderr); err != nil {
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
	if len(audit.events) != 1 {
		t.Fatalf("audit events = %+v, want one", audit.events)
	}
	if e := audit.events[0]; e.Actor != domain.AuditActorCLI || e.ActorKeyID != nil || e.RequestID != nil ||
		e.Action != "api_key.create" || e.TargetID != repo.key.ID || e.TargetName != "ops" {
		t.Errorf("audit event = %+v", e)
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
		if err := createKey(t.Context(), repo, &recordingAuditRepo{}, args, &out, &out); err == nil || repo.hash != "" {
			t.Errorf("args %q: error = %v, stored %v; want an error and nothing stored", args, err, repo.hash != "")
		}
	}
}

func TestCreateKeyAuditFailureIsAWarning(t *testing.T) {
	repo := &recordingKeyRepo{}
	audit := &recordingAuditRepo{err: errors.New("database is down")}
	var stdout, stderr bytes.Buffer

	if err := createKey(t.Context(), repo, audit, []string{"-name", "ops"}, &stdout, &stderr); err != nil {
		t.Fatalf("createKey() error = %v; the key exists, so it must still succeed", err)
	}
	if !auth.LooksLikeKey(strings.TrimSpace(stdout.String())) {
		t.Errorf("stdout = %q, want the key", stdout.String())
	}
	if !strings.Contains(stderr.String(), "not recorded in the audit log") {
		t.Errorf("stderr = %q, want a warning", stderr.String())
	}
}
