package notify

import (
	"context"
	"crypto/rand"
	"errors"

	"github.com/askii12/api-observatory/internal/domain"
)

type channelReader interface {
	GetForDelivery(ctx context.Context, id string) (*domain.NotificationChannel, error)
}

// ChannelTester sends a test event to one channel on request, so a user can
// check the URL and the signature before an incident happens.
type ChannelTester struct {
	channels channelReader
	sender   Sender
}

func NewChannelTester(channels channelReader, sender Sender) *ChannelTester {
	return &ChannelTester{channels: channels, sender: sender}
}

// SendTest delivers a test event to the channel, enabled or not. It returns
// an error only if the channel cannot be read (domain.ErrNotFound if it does
// not exist); a failed delivery is reported in the result. Test events are
// not stored and not retried.
func (t *ChannelTester) SendTest(ctx context.Context, channelID string) (domain.ChannelTestResult, error) {
	channel, err := t.channels.GetForDelivery(ctx, channelID)
	if err != nil {
		return domain.ChannelTestResult{}, err
	}

	sendErr := t.sender.Send(ctx, domain.NotificationDelivery{
		ID:            "test-" + rand.Text(),
		Event:         domain.NotificationEventTest,
		ChannelID:     channel.ID,
		ChannelType:   channel.Type,
		ChannelURL:    deref(channel.URL),
		ChannelSecret: channel.Secret,
		Recipients:    channel.Recipients,
	})
	if sendErr == nil {
		return domain.ChannelTestResult{Delivered: true}, nil
	}

	result := domain.ChannelTestResult{Error: truncate(sendErr.Error(), maxErrorLength)}
	var webhookErr *Error
	if errors.As(sendErr, &webhookErr) {
		result.StatusCode = webhookErr.StatusCode
	}
	return result, nil
}
