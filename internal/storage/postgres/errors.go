package postgres

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// PostgreSQL SQLSTATE codes the repositories translate into domain errors.
const (
	foreignKeyViolation       = "23503"
	invalidTextRepresentation = "22P02"
)

func hasSQLState(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func isForeignKeyViolation(err error) bool {
	return hasSQLState(err, foreignKeyViolation)
}

// isInvalidID reports whether PostgreSQL rejected an ID that is not a valid
// UUID. Such an ID cannot match any row, so callers report it as not found.
//
// IDs are compared as UUIDs (id = $1), not as text (id::text = $1): casting
// the column hides it from its primary key index and forces a full scan.
func isInvalidID(err error) bool {
	return hasSQLState(err, invalidTextRepresentation)
}
