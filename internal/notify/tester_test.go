package notify

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/askii12/api-observatory/internal/domain"
)

type fakeChannels map[string]domain.NotificationChannel

func (f fakeChannels) GetForDelivery(_ context.Context, id string) (*domain.NotificationChannel, error) {
	channel, ok := f[id]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return &channel, nil
}

func TestChannelTester(t *testing.T) {
	channels := fakeChannels{"c-1": {ID: "c-1", Type: domain.ChannelTypeWebhook, URL: new("https://hooks.example.com"), Secret: testSecret, Enabled: false}}

	var sent domain.NotificationDelivery
	tests := []struct {
		name    string
		sendErr error
		want    domain.ChannelTestResult
	}{
		{name: "delivered", want: domain.ChannelTestResult{Delivered: true}},
		{name: "rejected", sendErr: &Error{StatusCode: 401, msg: "unexpected HTTP status code: 401"},
			want: domain.ChannelTestResult{StatusCode: 401, Error: "unexpected HTTP status code: 401"}},
		{name: "unreachable", sendErr: &Error{msg: "request failed: timeout"},
			want: domain.ChannelTestResult{Error: "request failed: timeout"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tester := NewChannelTester(channels, fakeSender{func(_ context.Context, d domain.NotificationDelivery) error {
				sent = d
				return tt.sendErr
			}})

			result, err := tester.SendTest(context.Background(), "c-1")
			if err != nil || result != tt.want {
				t.Fatalf("SendTest() = %+v, %v; want %+v", result, err, tt.want)
			}
			// Sent even though the channel is disabled, as a test event.
			if sent.Event != "test" || sent.ChannelURL != "https://hooks.example.com" ||
				sent.ChannelSecret != testSecret || !strings.HasPrefix(sent.ID, "test-") || len(sent.ID) < 20 {
				t.Errorf("sent = %+v", sent)
			}
		})
	}

	_, err := NewChannelTester(channels, fakeSender{}).SendTest(context.Background(), "missing")
	if !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown channel: error = %v, want ErrNotFound", err)
	}
}
