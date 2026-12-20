package domain

import (
	"context"
	"time"
)

// Audit log (ADR-0020): one event per successful configuration change. An
// event names what changed, never the values.

// AuditActor is who made a change.
type AuditActor string

const (
	// AuditActorAPIKey: a request authenticated with an API key.
	AuditActorAPIKey AuditActor = "api_key"
	// AuditActorCLI: the "api create-key" command.
	AuditActorCLI AuditActor = "cli"
)

// AuditTargetType is the kind of object a change applies to.
type AuditTargetType string

const (
	AuditTargetMonitor             AuditTargetType = "monitor"
	AuditTargetNotificationChannel AuditTargetType = "notification_channel"
	AuditTargetMaintenanceWindow   AuditTargetType = "maintenance_window"
	AuditTargetAPIKey              AuditTargetType = "api_key"
	AuditTargetIncident            AuditTargetType = "incident"
)

func (t AuditTargetType) Valid() bool {
	switch t {
	case AuditTargetMonitor, AuditTargetNotificationChannel, AuditTargetMaintenanceWindow, AuditTargetAPIKey, AuditTargetIncident:
		return true
	}
	return false
}

// AuditVerb is what was done to the target.
type AuditVerb string

const (
	AuditCreate AuditVerb = "create"
	AuditUpdate AuditVerb = "update"
	AuditDelete AuditVerb = "delete"
	// AuditAcknowledge applies to incidents only (ADR-0023).
	AuditAcknowledge AuditVerb = "acknowledge"
)

// AuditAction names an event, such as "monitor.update".
func AuditAction(target AuditTargetType, verb AuditVerb) string {
	return string(target) + "." + string(verb)
}

// ValidAuditAction reports whether action is one an event can have. API
// keys are never updated.
func ValidAuditAction(action string) bool {
	if action == AuditAction(AuditTargetIncident, AuditAcknowledge) {
		return true
	}
	for _, target := range []AuditTargetType{
		AuditTargetMonitor, AuditTargetNotificationChannel, AuditTargetMaintenanceWindow, AuditTargetAPIKey,
	} {
		for _, verb := range []AuditVerb{AuditCreate, AuditUpdate, AuditDelete} {
			if target == AuditTargetAPIKey && verb == AuditUpdate {
				continue
			}
			if action == AuditAction(target, verb) {
				return true
			}
		}
	}
	return false
}

// AuditEvent is one recorded change.
type AuditEvent struct {
	ID         string     `json:"id"`
	OccurredAt time.Time  `json:"occurred_at"`
	Actor      AuditActor `json:"actor"`
	// ActorKeyID and ActorKeyName identify the key that made the change,
	// with its name at that time; nil for the CLI. The key may since have
	// been deleted.
	ActorKeyID   *string         `json:"actor_key_id"`
	ActorKeyName *string         `json:"actor_key_name"`
	Action       string          `json:"action"`
	TargetType   AuditTargetType `json:"target_type"`
	TargetID     string          `json:"target_id"`
	// TargetName is the target's name or title at that time.
	TargetName string `json:"target_name"`
	// Fields are the names of the fields an update changed, sorted; empty
	// for create and delete.
	Fields []string `json:"fields"`
	// RequestID is the request's X-Request-ID; nil for the CLI.
	RequestID *string `json:"request_id"`
}

// AuditFilter selects events; zero values select all.
type AuditFilter struct {
	TargetType AuditTargetType
	TargetID   string
	ActorKeyID string
	Action     string
	// Since (inclusive) and Until (exclusive) bound OccurredAt.
	Since  *time.Time
	Until  *time.Time
	Limit  int
	Offset int
}

type AuditRepository interface {
	// Record stores the event and sets its ID.
	Record(ctx context.Context, event *AuditEvent) error
	// List returns events newest first.
	List(ctx context.Context, filter AuditFilter) ([]AuditEvent, error)
}
