package postgres

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/domain"
)

func createTestKey(t *testing.T, repo *APIKeyRepository, name string, role domain.Role) (*domain.APIKey, string) {
	t.Helper()
	secret, prefix, hash := auth.NewKey()
	key := &domain.APIKey{Name: name, Role: role, Prefix: prefix}
	if err := repo.Create(context.Background(), key, hash); err != nil {
		t.Fatalf("create key: %v", err)
	}
	return key, secret
}

func TestAPIKeyRepository(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewAPIKeyRepository(db)
	ctx := context.Background()

	admin, secret := createTestKey(t, repo, "ops", domain.RoleAdmin)
	if admin.ID == "" || admin.CreatedAt.IsZero() || admin.LastUsedAt != nil {
		t.Fatalf("created key = %+v", admin)
	}

	got, err := repo.Authenticate(ctx, auth.Hash(secret))
	if err != nil || got.ID != admin.ID || got.Role != domain.RoleAdmin {
		t.Fatalf("Authenticate() = %+v, %v", got, err)
	}

	var firstUse, secondUse string
	if err := db.QueryRow(`SELECT last_used_at::text FROM api_keys WHERE id = $1`, admin.ID).Scan(&firstUse); err != nil {
		t.Fatalf("last_used_at not set: %v", err)
	}
	if _, err := repo.Authenticate(ctx, auth.Hash(secret)); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT last_used_at::text FROM api_keys WHERE id = $1`, admin.ID).Scan(&secondUse); err != nil {
		t.Fatal(err)
	}
	if firstUse != secondUse {
		t.Errorf("last_used_at moved from %s to %s within a minute, want at most one write a minute", firstUse, secondUse)
	}

	if _, err := repo.Authenticate(ctx, auth.Hash("obs_unknown")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown key: error = %v, want ErrNotFound", err)
	}

	viewer, viewerSecret := createTestKey(t, repo, "dashboard", domain.RoleViewer)
	keys, err := repo.List(ctx)
	if err != nil || len(keys) != 2 || keys[0].ID != viewer.ID {
		t.Fatalf("List() = %+v, %v; want 2 keys, newest first", keys, err)
	}

	if err := repo.Delete(ctx, viewer.ID); err != nil {
		t.Fatalf("Delete(viewer) error = %v", err)
	}
	if _, err := repo.Authenticate(ctx, auth.Hash(viewerSecret)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("deleted key still authenticates: %v", err)
	}
	for _, id := range []string{viewer.ID, "00000000-0000-0000-0000-000000000000", "nope"} {
		if err := repo.Delete(ctx, id); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("Delete(%q) error = %v, want ErrNotFound", id, err)
		}
	}

	if err := repo.Delete(ctx, admin.ID); !errors.Is(err, domain.ErrLastAdminKey) {
		t.Errorf("Delete(last admin) error = %v, want ErrLastAdminKey", err)
	}
}

// Two admins deleting each other's keys at once must not leave none.
func TestAPIKeyConcurrentAdminDeletes(t *testing.T) {
	db, _ := setupIntegrationDB(t)
	repo := NewAPIKeyRepository(db)

	first, _ := createTestKey(t, repo, "a", domain.RoleAdmin)
	second, _ := createTestKey(t, repo, "b", domain.RoleAdmin)

	// Hold the admin rows, so both deletes are in flight at once: each has
	// read its key and waits on the lock. Without the repository's own lock
	// they would both see two admins and both delete.
	blocker, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocker.Exec(`SELECT id FROM api_keys WHERE role = 'admin' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}

	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, id := range []string{first.ID, second.ID} {
		wg.Go(func() { errs[i] = repo.Delete(context.Background(), id) })
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := db.QueryRow(`
			SELECT COUNT(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
		`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("deletes waiting on the lock = %d, want 2", waiting)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()

	deleted, refused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			deleted++
		case errors.Is(err, domain.ErrLastAdminKey):
			refused++
		default:
			t.Errorf("Delete() error = %v", err)
		}
	}
	if deleted != 1 || refused != 1 {
		t.Errorf("deleted %d, refused %d; want 1 and 1", deleted, refused)
	}

	var admins int
	if err := db.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE role = 'admin'`).Scan(&admins); err != nil || admins != 1 {
		t.Errorf("admin keys left = %d, err %v; want 1", admins, err)
	}
}
