package domain

import (
	"strings"
	"testing"
)

func TestValidSlackWebhookURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://hooks.slack.com/services/T000/B000/XXXX": true,
		"http://hooks.slack.com/services/T000/B000/XXXX":  false,
		"https://hooks.slack.com/services/":               false,
		"https://hooks.slack.com/workflows/T000/A000":     false,
		"https://hooks.slack.com.evil.example/services/x": false,
		"https://user@hooks.slack.com/services/x":         false,
		"https://example.com/services/x":                  false,
		"not a url":                                       false,
	} {
		if got := ValidSlackWebhookURL(raw); got != want {
			t.Errorf("ValidSlackWebhookURL(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestValidRecipients(t *testing.T) {
	for _, c := range []struct {
		recipients []string
		want       bool
	}{
		{[]string{"ops@example.com"}, true},
		{[]string{"ops@example.com", "oncall+api@sub.example.org"}, true},
		{nil, false},
		{[]string{"ops@example.com", "OPS@example.com"}, false}, // duplicate
		{[]string{"Ops <ops@example.com>"}, false},
		{[]string{"ops@example.com\r\nBcc: x@example.com"}, false},
		{[]string{"ops@localhost"}, false},
		{[]string{"ops"}, false},
		{[]string{strings.Repeat("a", 250) + "@example.com"}, false},
		{strings.Split(strings.Repeat("a@example.com,", 11), ",")[:11], false},
	} {
		if got := ValidRecipients(c.recipients); got != c.want {
			t.Errorf("ValidRecipients(%q) = %v, want %v", c.recipients, got, c.want)
		}
	}
}
