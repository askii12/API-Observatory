package retention

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

const (
	// Interval is how often the pruner runs; it also runs at startup.
	Interval = time.Hour

	// BatchSize is how many rows one DELETE removes: small enough for a
	// short transaction, large enough to drain a backlog quickly.
	BatchSize = 10_000
)

// Store is the database side of the pruner (postgres.RetentionStore).
type Store interface {
	// TryLock takes the cluster-wide pruner lock; ok is false if another
	// worker holds it.
	TryLock(ctx context.Context) (unlock func(), ok bool, err error)
	DeleteProbeResultsBefore(ctx context.Context, cutoff time.Time, limit int) (int, error)
	DeleteSettledNotificationsBefore(ctx context.Context, cutoff time.Time, limit int) (int, error)
	// DeleteLocationsInactiveSince deletes schedules of locations not seen
	// since cutoff, and the locations once they have none (ADR-0011).
	DeleteLocationsInactiveSince(ctx context.Context, cutoff time.Time, limit int) (int, error)
	// DeleteDailyChecksBefore deletes daily check counts of days before
	// cutoff (ADR-0013).
	DeleteDailyChecksBefore(ctx context.Context, cutoff time.Time, limit int) (int, error)
	// DeleteMaintenanceEndedBefore deletes maintenance windows that ended
	// before cutoff (ADR-0016).
	DeleteMaintenanceEndedBefore(ctx context.Context, cutoff time.Time, limit int) (int, error)
	// DeleteAuditEventsBefore deletes audit events older than cutoff
	// (ADR-0020).
	DeleteAuditEventsBefore(ctx context.Context, cutoff time.Time, limit int) (int, error)
}

// Pruner deletes probe results and settled notifications past their
// retention. It runs in the worker process; with several workers, the one
// holding the lock prunes and the others skip the round.
type Pruner struct {
	store   Store
	config  Config
	logger  *slog.Logger
	metrics *Metrics
	now     func() time.Time
}

func NewPruner(store Store, config Config, logger *slog.Logger, metrics *Metrics) (*Pruner, error) {
	if store == nil {
		return nil, errors.New("retention store must not be nil")
	}
	if logger == nil {
		return nil, errors.New("logger must not be nil")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if metrics == nil {
		metrics = NewMetrics(nil)
	}
	return &Pruner{store: store, config: config, logger: logger, metrics: metrics, now: time.Now}, nil
}

// Run prunes at once and then every Interval until ctx is cancelled. A
// failed round is logged and retried at the next interval. A DELETE in
// progress at shutdown is cancelled and rolled back; nothing is lost, the
// rows are deleted next time.
func (p *Pruner) Run(ctx context.Context) {
	if p.config.ProbeResults == 0 && p.config.Notifications == 0 && p.config.AuditLog == 0 {
		p.logger.InfoContext(ctx, "retention disabled: data is kept forever")
		return
	}

	ticker := time.NewTicker(Interval)
	defer ticker.Stop()

	for {
		if err := p.prune(ctx); err != nil && ctx.Err() == nil {
			p.logger.ErrorContext(ctx, "prune expired data failed", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// table is one kind of data the pruner deletes.
type table struct {
	name      string
	retention time.Duration
	delete    func(ctx context.Context, cutoff time.Time, limit int) (int, error)
}

func (p *Pruner) prune(ctx context.Context) error {
	unlock, ok, err := p.store.TryLock(ctx)
	if err != nil {
		p.metrics.runs.WithLabelValues(runError).Inc()
		return err
	}
	if !ok {
		p.metrics.runs.WithLabelValues(runSkipped).Inc()
		p.logger.DebugContext(ctx, "prune skipped: another worker holds the retention lock")
		return nil
	}
	defer unlock()

	for _, t := range []table{
		{name: TableProbeResults, retention: p.config.ProbeResults, delete: p.store.DeleteProbeResultsBefore},
		{name: TableNotifications, retention: p.config.Notifications, delete: p.store.DeleteSettledNotificationsBefore},
		{name: TableLocations, retention: domain.LocationExpiry, delete: p.store.DeleteLocationsInactiveSince},
		{name: TableDailyChecks, retention: domain.DailyChecksExpiry, delete: p.store.DeleteDailyChecksBefore},
		{name: TableMaintenance, retention: domain.MaintenanceExpiry, delete: p.store.DeleteMaintenanceEndedBefore},
		{name: TableAuditEvents, retention: p.config.AuditLog, delete: p.store.DeleteAuditEventsBefore},
	} {
		if t.retention == 0 {
			continue
		}
		if err := p.pruneTable(ctx, t); err != nil {
			p.metrics.runs.WithLabelValues(runError).Inc()
			return err
		}
	}

	p.metrics.runs.WithLabelValues(runCompleted).Inc()
	p.metrics.lastSuccess.SetToCurrentTime()
	return nil
}

// pruneTable deletes batches until one comes back short. The cutoff is fixed
// for the round, so rows that expire meanwhile wait for the next one.
func (p *Pruner) pruneTable(ctx context.Context, t table) error {
	cutoff := p.now().Add(-t.retention)
	started := time.Now()
	total := 0

	for {
		deleted, err := t.delete(ctx, cutoff, BatchSize)
		total += deleted
		p.metrics.deleted.WithLabelValues(t.name).Add(float64(deleted))
		if err != nil {
			if total > 0 {
				p.logger.InfoContext(ctx, "pruned expired data before an error", "table", t.name, "rows", total)
			}
			return err
		}
		if deleted < BatchSize {
			break
		}
	}

	if total > 0 {
		p.logger.InfoContext(ctx, "pruned expired data",
			"table", t.name,
			"rows", total,
			"cutoff", cutoff.UTC(),
			"duration", time.Since(started),
		)
	}
	return nil
}
