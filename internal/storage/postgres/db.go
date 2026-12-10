package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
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

	db := stdlib.OpenDB(*connConfig, stdlib.OptionAfterConnect(scanTimestampsInUTC))

	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}

	return db, nil
}

// scanTimestampsInUTC makes timestamptz values scan as UTC times. By default
// pgx returns them in the process's local time zone, so the API's JSON
// carried the host's offset: +05:00 on one machine, Z in a container. The
// instant is unchanged; only its representation becomes the same everywhere.
func scanTimestampsInUTC(_ context.Context, conn *pgx.Conn) error {
	conn.TypeMap().RegisterType(&pgtype.Type{
		Name:  "timestamptz",
		OID:   pgtype.TimestamptzOID,
		Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC},
	})
	return nil
}
