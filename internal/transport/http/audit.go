package httptransport

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/metrics"
)

// auditWriteTimeout bounds recording one event. The write does not use the
// request's own deadline: a client that disconnects after a change must not
// leave it unrecorded.
const auditWriteTimeout = 5 * time.Second

// apiKeyContextKey carries the authenticated *domain.APIKey.
type apiKeyContextKey struct{}

// Auditor records configuration changes in the audit log (ADR-0020). A nil
// Auditor records nothing.
//
// An event is written after the change succeeded, outside its transaction.
// A failed write is logged and counted, and the response is unchanged.
type Auditor struct {
	repo     domain.AuditRepository
	failures prometheus.Counter
	now      func() time.Time
}

// NewAuditor registers observatory_api_audit_write_failures_total with
// registerer (nil: not exported).
func NewAuditor(repo domain.AuditRepository, registerer prometheus.Registerer) *Auditor {
	a := &Auditor{
		repo: repo,
		failures: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: "api",
			Name:      "audit_write_failures_total",
			Help:      "Configuration changes made whose audit event could not be written.",
		}),
		now: time.Now,
	}
	if registerer != nil {
		registerer.MustRegister(a.failures)
	}
	return a
}

func (a *Auditor) created(r *http.Request, target domain.AuditTargetType, id, name string) {
	a.record(r, domain.AuditAction(target, domain.AuditCreate), target, id, name, nil)
}

// acknowledged records that an incident was acknowledged (ADR-0023).
func (a *Auditor) acknowledged(r *http.Request, incident *domain.Incident, name string) {
	a.record(r, domain.AuditAction(domain.AuditTargetIncident, domain.AuditAcknowledge), domain.AuditTargetIncident, incident.ID, name, nil)
}

func (a *Auditor) deleted(r *http.Request, target domain.AuditTargetType, id, name string) {
	a.record(r, domain.AuditAction(target, domain.AuditDelete), target, id, name, nil)
}

// updated records the names of the fields whose API representation differs
// between before and after, plus extra (fields the API never returns, such
// as a channel secret that was replaced).
func (a *Auditor) updated(r *http.Request, target domain.AuditTargetType, id, name string, before, after any, extra ...string) {
	if a == nil {
		return
	}
	fields, err := changedFields(before, after)
	if err != nil {
		a.failed(r.Context(), domain.AuditAction(target, domain.AuditUpdate), target, id, err)
		return
	}
	for _, field := range extra {
		if !slices.Contains(fields, field) {
			fields = append(fields, field)
		}
	}
	slices.Sort(fields)
	a.record(r, domain.AuditAction(target, domain.AuditUpdate), target, id, name, fields)
}

func (a *Auditor) record(r *http.Request, action string, target domain.AuditTargetType, id, name string, fields []string) {
	if a == nil {
		return
	}
	ctx := r.Context()
	key, ok := ctx.Value(apiKeyContextKey{}).(*domain.APIKey)
	if !ok {
		// Every audited route requires a key; reaching here is a wiring bug.
		a.failed(ctx, action, target, id, errNoAuditActor)
		return
	}

	event := &domain.AuditEvent{
		OccurredAt:   a.now().UTC(),
		Actor:        domain.AuditActorAPIKey,
		ActorKeyID:   &key.ID,
		ActorKeyName: &key.Name,
		Action:       action,
		TargetType:   target,
		TargetID:     id,
		TargetName:   name,
		Fields:       fields,
	}
	if info, ok := ctx.Value(requestInfoContextKey{}).(*requestInfo); ok && info.requestID != "" {
		event.RequestID = &info.requestID
	}

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditWriteTimeout)
	defer cancel()
	if err := a.repo.Record(writeCtx, event); err != nil {
		a.failed(ctx, action, target, id, err)
	}
}

func (a *Auditor) failed(ctx context.Context, action string, target domain.AuditTargetType, id string, err error) {
	a.failures.Inc()
	LoggerFromContext(ctx).ErrorContext(ctx, "failed to write audit event",
		"action", action,
		"target_type", target,
		"target_id", id,
		"error", err,
	)
}

type auditError string

func (e auditError) Error() string { return string(e) }

const errNoAuditActor = auditError("no API key in request context")

// serverSetFields are left out of the comparison: the server sets them, so
// they say nothing about what the request changed.
var serverSetFields = map[string]bool{
	"id": true, "created_at": true, "updated_at": true, "next_run_at": true,
	"state": true, "last_used_at": true,
}

// changedFields compares the JSON representations of before and after and
// returns the names of the top-level fields that differ, sorted. Times are
// compared as instants to the microsecond PostgreSQL keeps.
func changedFields(before, after any) ([]string, error) {
	old, err := jsonFields(before)
	if err != nil {
		return nil, err
	}
	updated, err := jsonFields(after)
	if err != nil {
		return nil, err
	}

	fields := []string{}
	for name, value := range updated {
		if !serverSetFields[name] && !sameJSON(old[name], value) {
			fields = append(fields, name)
		}
	}
	for name := range old {
		if _, ok := updated[name]; !ok && !serverSetFields[name] {
			fields = append(fields, name)
		}
	}
	slices.Sort(fields)
	return fields, nil
}

func jsonFields(value any) (map[string]json.RawMessage, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	err = json.Unmarshal(data, &fields)
	return fields, err
}

func sameJSON(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var ta, tb time.Time
	if json.Unmarshal(a, &ta) == nil && json.Unmarshal(b, &tb) == nil {
		return ta.Truncate(time.Microsecond).Equal(tb.Truncate(time.Microsecond))
	}
	return false
}
