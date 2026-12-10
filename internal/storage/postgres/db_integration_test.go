package postgres

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"
)

func TestOpenScansTimestampsInUTC(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping PostgreSQL integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db, err := Open(ctx, dsn, nil)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()

	// A non-UTC session time zone must not matter either.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("get connection: %v", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "SET TIME ZONE 'Asia/Tashkent'"); err != nil {
		t.Fatalf("set session time zone: %v", err)
	}

	var got time.Time
	var nullable sql.NullTime
	err = conn.QueryRowContext(
		ctx,
		"SELECT '2026-01-01 12:00:00+05'::timestamptz, '2026-01-01 12:00:00+05'::timestamptz",
	).Scan(&got, &nullable)
	if err != nil {
		t.Fatalf("query: %v", err)
	}

	want := time.Date(2026, 1, 1, 7, 0, 0, 0, time.UTC)

	for name, value := range map[string]time.Time{"time.Time": got, "sql.NullTime": nullable.Time} {
		// Compared by pointer: time.Local is a different *Location even when
		// the host itself runs in UTC.
		if value.Location() != time.UTC {
			t.Errorf("%s location = %v, want UTC", name, value.Location())
		}
		if !value.Equal(want) {
			t.Errorf("%s = %v, want the instant %v", name, value, want)
		}
		if formatted := value.Format(time.RFC3339); formatted != "2026-01-01T07:00:00Z" {
			t.Errorf("%s formats as %s, want 2026-01-01T07:00:00Z", name, formatted)
		}
	}
}
