package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

// SlackSender posts notifications to Slack incoming webhooks (ADR-0014),
// through the same SSRF-protected client and retry rules as webhooks.
type SlackSender struct {
	client       ClientFunc
	timeout      time.Duration
	dashboardURL string
}

func NewSlackSender(client ClientFunc, timeout time.Duration, dashboardURL string) *SlackSender {
	return &SlackSender{client: client, timeout: timeout, dashboardURL: dashboardURL}
}

type slackPayload struct {
	Text   string       `json:"text"`
	Blocks []slackBlock `json:"blocks"`
}

type slackBlock struct {
	Type string    `json:"type"`
	Text slackText `json:"text"`
}

type slackText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (s *SlackSender) Send(ctx context.Context, d domain.NotificationDelivery) error {
	body, err := json.Marshal(slackMessage(newMessage(d, s.dashboardURL), d.Event))
	if err != nil {
		return &Error{msg: fmt.Sprintf("encode payload: %v", err)}
	}
	return postJSON(ctx, s.client, s.timeout, d.ChannelURL, body, nil)
}

var slackIcons = map[string]string{
	domain.NotificationEventOpened:   ":red_circle:",
	domain.NotificationEventResolved: ":large_green_circle:",
	domain.NotificationEventTest:     ":white_check_mark:",
}

// slackMessage renders m in mrkdwn. Every untrusted value is escaped, so a
// monitor name or an error cannot form links, mentions or formatting.
func slackMessage(m message, event string) slackPayload {
	var b strings.Builder
	b.WriteString(slackIcons[event] + " *" + slackEscape(m.Title) + "*")
	if m.Monitor != "" {
		b.WriteString(": " + slackEscape(m.Monitor))
	}
	for _, line := range m.Lines {
		b.WriteString("\n" + slackEscape(line))
	}
	if m.Error != "" {
		// A backtick would end the code span.
		b.WriteString("\n`" + strings.ReplaceAll(slackEscape(m.Error), "`", "'") + "`")
	}
	if m.Link != "" {
		b.WriteString("\n<" + slackEscape(m.Link) + "|Open in API Observatory>")
	}
	return slackPayload{
		Text:   slackEscape(m.Summary()),
		Blocks: []slackBlock{{Type: "section", Text: slackText{Type: "mrkdwn", Text: b.String()}}},
	}
}

// slackEscape escapes the three characters Slack's mrkdwn requires.
func slackEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}
