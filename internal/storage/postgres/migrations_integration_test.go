package postgres

// Tests of the migration runner against real PostgreSQL. They live here, not
// in package migrations, because all database tests must share one package to
// run sequentially (see worker_integration_test.go).

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/askii12/api-observatory/migrations"
)

// openEmptySchema returns a pool whose connections use a new, empty schema in
// the test database, so migrations run from scratch without touching the
// tables other tests use. The schema is dropped when the test ends.
func openEmptySchema(t *testing.T) *sql.DB {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	admin, err := Open(ctx, dsn, nil)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	schema := fmt.Sprintf("migration_test_%d", time.Now().UnixNano())
	if _, err := admin.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()

		if _, err := admin.ExecContext(cleanupCtx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("drop schema: %v", err)
		}
	})

	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()

	db, err := Open(ctx, parsed.String(), nil)
	if err != nil {
		t.Fatalf("open schema %s: %v", schema, err)
	}
	// Closed before the schema is dropped: cleanups run in reverse order.
	t.Cleanup(func() { _ = db.Close() })

	return db
}

func countAppliedMigrations(t *testing.T, db *sql.DB) int {
	t.Helper()

	var count int
	if err := db.QueryRowContext(
		context.Background(),
		"SELECT COUNT(*) FROM schema_migrations",
	).Scan(&count); err != nil {
		t.Fatalf("count applied migrations: %v", err)
	}

	return count
}

func migrationFileCount(t *testing.T) int {
	t.Helper()

	entries, err := migrations.Files.ReadDir(".")
	if err != nil {
		t.Fatalf("list migration files: %v", err)
	}

	return len(entries)
}

func TestMigrationsRunIsIdempotent(t *testing.T) {
	db := openEmptySchema(t)
	ctx := context.Background()

	for run := 1; run <= 2; run++ {
		if err := migrations.Run(ctx, db); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}

	if got, want := countAppliedMigrations(t, db), migrationFileCount(t); got != want {
		t.Errorf("applied migrations = %d, want %d", got, want)
	}
}

// Several API replicas starting at once must not fail or apply a migration
// twice. Without the advisory lock they race on CREATE TABLE and on the
// schema_migrations primary key, and all but one exit with an error.
func TestMigrationsRunConcurrently(t *testing.T) {
	db := openEmptySchema(t)
	ctx := context.Background()

	const replicas = 5

	start := make(chan struct{})
	errs := make(chan error, replicas)

	var wg sync.WaitGroup
	for range replicas {
		wg.Go(func() {
			<-start
			errs <- migrations.Run(ctx, db)
		})
	}

	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Run() error = %v", err)
		}
	}

	if got, want := countAppliedMigrations(t, db), migrationFileCount(t); got != want {
		t.Errorf("applied migrations = %d, want %d", got, want)
	}
}
