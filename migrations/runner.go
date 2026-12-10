package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"sort"
)

// lockKey identifies the advisory lock that serializes migrations across
// processes. Any constant works as long as nothing else in the database uses
// it; this one is the ASCII bytes of "apiobsmg".
const lockKey int64 = 0x6170696f62736d67

// Run applies the embedded migrations that are not yet recorded in
// schema_migrations, in file name order.
//
// Several API replicas may start at once and run it concurrently. Each step
// runs in its own transaction that first takes a transaction-scoped advisory
// lock, so only one process migrates at a time; the others wait, then see the
// step recorded and skip it. The lock is released on commit or rollback, and
// by PostgreSQL if the connection dies, so a crashed process cannot leave the
// database locked.
func Run(ctx context.Context, db *sql.DB) error {
	err := inLockedTx(ctx, db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS schema_migrations (
				version TEXT PRIMARY KEY,
				applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
			)
		`)
		return err
	})
	if err != nil {
		return fmt.Errorf("create migrations table: %w", err)
	}

	files, err := fs.Glob(Files, "*.sql")
	if err != nil {
		return fmt.Errorf("find migration files: %w", err)
	}

	sort.Strings(files)

	for _, filename := range files {
		if err := inLockedTx(ctx, db, func(tx *sql.Tx) error {
			return apply(ctx, tx, filename)
		}); err != nil {
			return err
		}
	}

	return nil
}

// apply runs one migration unless it is already recorded. It must run while
// holding the migration lock: the check and the change are then atomic with
// respect to other processes.
func apply(ctx context.Context, tx *sql.Tx, filename string) error {
	var applied bool

	err := tx.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM schema_migrations
			WHERE version = $1
		)
	`, filename).Scan(&applied)
	if err != nil {
		return fmt.Errorf("check migration %s: %w", filename, err)
	}

	if applied {
		return nil
	}

	content, err := Files.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("read migration %s: %w", filename, err)
	}

	if _, err := tx.ExecContext(ctx, string(content)); err != nil {
		return fmt.Errorf("execute migration %s: %w", filename, err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO schema_migrations (version)
		VALUES ($1)
	`, filename)
	if err != nil {
		return fmt.Errorf("record migration %s: %w", filename, err)
	}

	return nil
}

// inLockedTx runs fn in a transaction that holds the migration lock, and
// commits if fn succeeds. Waiting for the lock is bounded by ctx.
func inLockedTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	// After a successful Commit, Rollback is a no-op.
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", lockKey); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}

	if err := fn(tx); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}

	return nil
}
