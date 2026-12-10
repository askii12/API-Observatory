# Database migrations

Versioned SQL migrations belong here. Do not modify an already-applied migration; add a new migration instead.

## How they run

The API applies pending migrations on startup (`migrations.Run`), in file name order, recording each in `schema_migrations`. Each migration runs in its own transaction.

Several API replicas may start at the same time. Every step first takes a transaction-scoped PostgreSQL advisory lock (`pg_advisory_xact_lock`), so only one process migrates at a time; the others wait, then find the step recorded and skip it. The lock is released on commit or rollback, or by PostgreSQL if the connection drops, so a crashed process never leaves the database locked. Waiting is bounded by the API startup timeout.

Integration tests: `internal/storage/postgres/migrations_integration_test.go` runs the migrations from scratch in a temporary schema, including five concurrent runs.
