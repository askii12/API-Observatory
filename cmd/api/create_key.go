package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/config"
	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/storage/postgres"
	"github.com/askii12/api-observatory/migrations"
)

// runCreateKey implements "api create-key": it creates an API key directly
// in the database and prints it once. It is how the first admin key is made,
// when no key exists to call the API with (ADR-0006).
func runCreateKey(args []string) error {
	cfg, err := config.LoadAPI(os.Getenv)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()

	db, err := postgres.Open(ctx, cfg.DatabaseURL, nil)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer db.Close()

	// The command may run before the server has ever started.
	if err := migrations.Run(ctx, db); err != nil {
		return fmt.Errorf("run database migrations: %w", err)
	}

	return createKey(ctx, postgres.NewAPIKeyRepository(db), postgres.NewAuditRepository(db), args, os.Stdout, os.Stderr)
}

// createKey records the key in the audit log with the CLI as the actor
// (ADR-0020). If that fails the key still exists and is printed: it is shown
// only once, so the failure is a warning.
func createKey(
	ctx context.Context,
	repo domain.APIKeyRepository,
	audit domain.AuditRepository,
	args []string,
	stdout, stderr io.Writer,
) error {
	flags := flag.NewFlagSet("create-key", flag.ContinueOnError)
	flags.SetOutput(stderr)
	name := flags.String("name", "", "name to identify the key, e.g. ops or ci (required)")
	role := flags.String("role", string(domain.RoleViewer), "admin or viewer")
	if err := flags.Parse(args); err != nil {
		return err
	}

	keyName := strings.TrimSpace(*name)
	keyRole := domain.Role(*role)
	switch {
	case flags.NArg() > 0:
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	case keyName == "" || len(keyName) > 120:
		return errors.New("-name is required, at most 120 characters")
	case !keyRole.Valid():
		return fmt.Errorf("-role must be admin or viewer, got %q", *role)
	}

	secret, prefix, hash := auth.NewKey()
	key := domain.APIKey{Name: keyName, Role: keyRole, Prefix: prefix}
	if err := repo.Create(ctx, &key, hash); err != nil {
		return err
	}

	event := domain.AuditEvent{
		OccurredAt: time.Now().UTC(),
		Actor:      domain.AuditActorCLI,
		Action:     domain.AuditAction(domain.AuditTargetAPIKey, domain.AuditCreate),
		TargetType: domain.AuditTargetAPIKey,
		TargetID:   key.ID,
		TargetName: key.Name,
	}
	if err := audit.Record(ctx, &event); err != nil {
		fmt.Fprintf(stderr, "Warning: the key was created but not recorded in the audit log: %v\n", err)
	}

	// The key alone on stdout, so scripts can capture it; the rest on stderr.
	fmt.Fprintf(stderr, "Created %s key %q (id %s, %s). It is shown only once:\n",
		key.Role, key.Name, key.ID, key.CreatedAt.Format(time.RFC3339))
	fmt.Fprintln(stdout, secret)
	return nil
}
