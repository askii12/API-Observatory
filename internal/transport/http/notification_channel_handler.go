package httptransport

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/askii12/api-observatory/internal/domain"
)

type NotificationChannelHandler struct {
	repo   domain.NotificationChannelRepository
	tester ChannelTester
	audit  *Auditor
}

// ChannelTester sends a test event to a channel (notify.ChannelTester).
type ChannelTester interface {
	SendTest(ctx context.Context, channelID string) (domain.ChannelTestResult, error)
}

func NewNotificationChannelHandler(
	repo domain.NotificationChannelRepository,
	tester ChannelTester,
	audit *Auditor,
) *NotificationChannelHandler {
	return &NotificationChannelHandler{repo: repo, tester: tester, audit: audit}
}

// channelRequest is the body of both POST and PUT. type defaults to webhook
// on create and cannot change on update (ADR-0014). Each type has its own
// fields: webhook a URL and a secret, slack a Slack incoming webhook URL,
// email recipients. A webhook's secret is required on create and kept when
// omitted on update; it is never returned. On create enabled defaults to
// true; on update it is required, as for monitors. tags route incidents
// (ADR-0024): omitted, they are empty on create and kept on update; null or []
// clears them.
type channelRequest struct {
	Name       string             `json:"name"`
	Type       domain.ChannelType `json:"type"`
	URL        string             `json:"url"`
	Secret     *string            `json:"secret"`
	Recipients []string           `json:"recipients"`
	Enabled    *bool              `json:"enabled"`
	Tags       optionalStrings    `json:"tags"`
}

const invalidChannelFields = "invalid notification channel fields"

// toChannel validates the request for a channel of type t; create is false
// for PUT.
func (req channelRequest) toChannel(t domain.ChannelType, create bool) (*domain.NotificationChannel, bool) {
	channel := &domain.NotificationChannel{
		Name:    strings.TrimSpace(req.Name),
		Type:    t,
		Enabled: true,
	}
	tags, tagsOK := domain.NormalizeTags(req.Tags.Value)
	channel.Tags = tags
	if req.Enabled != nil {
		channel.Enabled = *req.Enabled
	}
	if req.Secret != nil {
		channel.Secret = *req.Secret
	}

	valid := channel.Name != "" && len(channel.Name) <= 120 && tagsOK
	if !create && req.Enabled == nil {
		valid = false
	}

	switch t {
	case domain.ChannelTypeWebhook:
		channel.URL = &req.URL
		valid = valid && validURL(req.URL) && req.Recipients == nil
		switch {
		case req.Secret != nil:
			valid = valid &&
				len(channel.Secret) >= domain.MinChannelSecretLength &&
				len(channel.Secret) <= domain.MaxChannelSecretLength
		case create:
			valid = false
		}
	case domain.ChannelTypeSlack:
		channel.URL = &req.URL
		valid = valid && domain.ValidSlackWebhookURL(req.URL) && req.Secret == nil && req.Recipients == nil
	case domain.ChannelTypeEmail:
		channel.Recipients = make([]string, len(req.Recipients))
		for i, r := range req.Recipients {
			channel.Recipients[i] = strings.TrimSpace(r)
		}
		valid = valid && req.URL == "" && req.Secret == nil && domain.ValidRecipients(channel.Recipients)
	default:
		valid = false
	}
	return channel, valid
}

func (h *NotificationChannelHandler) Create(w http.ResponseWriter, r *http.Request) {
	var req channelRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	channelType := req.Type
	if channelType == "" {
		channelType = domain.ChannelTypeWebhook
	}
	channel, valid := req.toChannel(channelType, true)
	if !valid {
		writeError(w, http.StatusBadRequest, invalidChannelFields)
		return
	}

	if err := h.repo.Create(r.Context(), channel); err != nil {
		writeInternalError(w, r, "failed to create notification channel", err)
		return
	}
	h.audit.created(r, domain.AuditTargetNotificationChannel, channel.ID, channel.Name)

	writeJSON(w, http.StatusCreated, channel)
}

func (h *NotificationChannelHandler) List(w http.ResponseWriter, r *http.Request) {
	channels, err := h.repo.List(r.Context())
	if err != nil {
		writeInternalError(w, r, "failed to list notification channels", err)
		return
	}

	writeJSON(w, http.StatusOK, channels)
}

func (h *NotificationChannelHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := channelID(w, r)
	if !ok {
		return
	}

	channel, err := h.repo.GetByID(r.Context(), id)
	if h.writeRepoError(w, r, err, "failed to get notification channel") {
		return
	}

	writeJSON(w, http.StatusOK, channel)
}

// Update serves PUT; see channelRequest for which fields are required.
func (h *NotificationChannelHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, ok := channelID(w, r)
	if !ok {
		return
	}

	var req channelRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	// The type cannot change: its fields would not carry over.
	current, err := h.repo.GetByID(r.Context(), id)
	if h.writeRepoError(w, r, err, "failed to get notification channel") {
		return
	}
	if req.Type != "" && req.Type != current.Type {
		writeError(w, http.StatusBadRequest, "notification channel type cannot change")
		return
	}
	channel, valid := req.toChannel(current.Type, false)
	if !valid {
		writeError(w, http.StatusBadRequest, invalidChannelFields)
		return
	}
	channel.ID = id
	if !req.Tags.Set {
		channel.Tags = current.Tags
	}

	if h.writeRepoError(w, r, h.repo.Update(r.Context(), channel), "failed to update notification channel") {
		return
	}
	// The secret is never returned, so a new one is listed by hand.
	var extra []string
	if channel.Secret != "" {
		extra = append(extra, "secret")
	}
	h.audit.updated(r, domain.AuditTargetNotificationChannel, id, channel.Name, current, channel, extra...)

	writeJSON(w, http.StatusOK, channel)
}

func (h *NotificationChannelHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id, ok := channelID(w, r)
	if !ok {
		return
	}

	// Read first: the audit log keeps the name of what was deleted.
	current, err := h.repo.GetByID(r.Context(), id)
	if h.writeRepoError(w, r, err, "failed to get notification channel") {
		return
	}
	if h.writeRepoError(w, r, h.repo.Delete(r.Context(), id), "failed to delete notification channel") {
		return
	}
	h.audit.deleted(r, domain.AuditTargetNotificationChannel, id, current.Name)

	w.WriteHeader(http.StatusNoContent)
}

func channelID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !uuidPattern.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid notification channel ID")
		return "", false
	}
	return id, true
}

// writeRepoError writes the response for a repository error and reports
// whether there was one.
func (h *NotificationChannelHandler) writeRepoError(w http.ResponseWriter, r *http.Request, err error, message string) bool {
	if errors.Is(err, domain.ErrNotFound) {
		writeError(w, http.StatusNotFound, "notification channel not found")
		return true
	}
	if err != nil {
		writeInternalError(w, r, message, err)
		return true
	}
	return false
}

// Test serves POST /api/v1/notification-channels/{id}/test: it sends a test
// event now and reports the outcome. A failed delivery is still 200: the
// request worked, and the result says what the receiver did.
func (h *NotificationChannelHandler) Test(w http.ResponseWriter, r *http.Request) {
	id, ok := channelID(w, r)
	if !ok {
		return
	}

	result, err := h.tester.SendTest(r.Context(), id)
	if h.writeRepoError(w, r, err, "failed to test notification channel") {
		return
	}

	writeJSON(w, http.StatusOK, result)
}
