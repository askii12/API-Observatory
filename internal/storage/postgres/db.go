package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// Open connects to PostgreSQL and checks the connection. Queries run inside
// a trace get a span from tracerProvider (see queryTracer); nil disables
// query tracing.
func Open(
	ctx context.Context,
	dsn string,
	tracerProvider trace.TracerProvider,
) (*sql.DB, error) {
	connConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}

	if tracerProvider == nil {
		tracerProvider = noop.NewTracerProvider()
	}
	connConfig.Tracer = newQueryTracer(tracerProvider)

	db := stdlib.OpenDB(*connConfig)

	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}

	return db, nil
}
