package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/askii12/api-observatory/internal/domain"
)

type APIKeyRepository struct {
	db *sql.DB
}

func NewAPIKeyRepository(db *sql.DB) *APIKeyRepository {
	return &APIKeyRepository{db: db}
}

const apiKeyColumns = `id, name, role, prefix, created_at, last_used_at`

func scanAPIKey(row rowScanner, key *domain.APIKey) error {
	var lastUsed sql.NullTime
	if err := row.Scan(&key.ID, &key.Name, &key.Role, &key.Prefix, &key.CreatedAt, &lastUsed); err != nil {
		return err
	}
	if lastUsed.Valid {
		key.LastUsedAt = &lastUsed.Time
	}
	return nil
}

func (r *APIKeyRepository) Create(ctx context.Context, key *domain.APIKey, keyHash string) error {
	const query = `
		INSERT INTO api_keys (name, role, prefix, key_hash)
		VALUES ($1, $2, $3, $4)
		RETURNING ` + apiKeyColumns

	if err := scanAPIKey(r.db.QueryRowContext(ctx, query, key.Name, key.Role, key.Prefix, keyHash), key); err != nil {
		return fmt.Errorf("create API key: %w", err)
	}
	return nil
}

func (r *APIKeyRepository) List(ctx context.Context) ([]domain.APIKey, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+apiKeyColumns+` FROM api_keys ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list API keys: %w", err)
	}
	defer rows.Close()

	keys := make([]domain.APIKey, 0)
	for rows.Next() {
		var key domain.APIKey
		if err := scanAPIKey(rows, &key); err != nil {
			return nil, fmt.Errorf("scan API key: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate API keys: %w", err)
	}
	return keys, nil
}

// Delete revokes a key. Deleting an admin key locks every admin key first,
// so two concurrent deletes cannot remove the last two admins together: the
// second waits, then sees only one left.
func (r *APIKeyRepository) Delete(ctx context.Context, id string) (err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete API key: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var role domain.Role
	err = tx.QueryRowContext(ctx, `SELECT role FROM api_keys WHERE id = $1`, id).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) || isInvalidID(err) {
		return fmt.Errorf("API key %s: %w", id, domain.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("find API key: %w", err)
	}

	if role == domain.RoleAdmin {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM api_keys WHERE role = 'admin' FOR UPDATE`)
		if err != nil {
			return fmt.Errorf("lock admin keys: %w", err)
		}
		admins, found := 0, false
		for rows.Next() {
			var adminID string
			if err := rows.Scan(&adminID); err != nil {
				rows.Close()
				return fmt.Errorf("scan admin key: %w", err)
			}
			admins++
			found = found || adminID == id
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate admin keys: %w", err)
		}
		if !found {
			// Deleted by a concurrent request while we waited for the lock.
			return fmt.Errorf("API key %s: %w", id, domain.ErrNotFound)
		}
		if admins <= 1 {
			return domain.ErrLastAdminKey
		}
	}

	if _, err = tx.ExecContext(ctx, `DELETE FROM api_keys WHERE id = $1`, id); err != nil {
		return fmt.Errorf("delete API key: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit delete API key: %w", err)
	}
	return nil
}

// Authenticate finds a key by hash and, at most once a minute, records that
// it was used: one round trip, and no write on most requests.
func (r *APIKeyRepository) Authenticate(ctx context.Context, keyHash string) (*domain.APIKey, error) {
	const query = `
		WITH touched AS (
			UPDATE api_keys SET last_used_at = NOW()
			WHERE key_hash = $1
			  AND (last_used_at IS NULL OR last_used_at < NOW() - INTERVAL '1 minute')
		)
		SELECT ` + apiKeyColumns + ` FROM api_keys WHERE key_hash = $1`

	var key domain.APIKey
	err := scanAPIKey(r.db.QueryRowContext(ctx, query, keyHash), &key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("authenticate API key: %w", err)
	}
	return &key, nil
}
