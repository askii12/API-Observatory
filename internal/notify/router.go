package notify

import (
	"context"
	"fmt"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// ChannelSender sends each notification with the sender for its channel's
// type (ADR-0014).
type ChannelSender struct {
	webhook, slack, email Sender
}

func NewChannelSender(webhook, slack, email Sender) *ChannelSender {
	return &ChannelSender{webhook: webhook, slack: slack, email: email}
}

func (c *ChannelSender) Send(ctx context.Context, d domain.NotificationDelivery) error {
	switch d.ChannelType {
	case domain.ChannelTypeWebhook:
		return c.webhook.Send(ctx, d)
	case domain.ChannelTypeSlack:
		return c.slack.Send(ctx, d)
	case domain.ChannelTypeEmail:
		return c.email.Send(ctx, d)
	default:
		return &Error{msg: fmt.Sprintf("unknown channel type %q", d.ChannelType), permanent: true}
	}
}

// Config is what every sender needs: the SSRF-protected HTTP client, the
// SMTP server and the dashboard address for links.
type Config struct {
	Client       ClientFunc
	Timeout      time.Duration
	SMTP         SMTPConfig
	DashboardURL string
}

// NewSender builds the ChannelSender for all channel types.
func NewSender(c Config) *ChannelSender {
	return NewChannelSender(
		NewWebhookSender(c.Client, c.Timeout),
		NewSlackSender(c.Client, c.Timeout, c.DashboardURL),
		NewEmailSender(c.SMTP, c.Timeout, c.DashboardURL),
	)
}
