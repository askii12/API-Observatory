package domain

import (
	"net/mail"
	"net/url"
	"strings"
)

// Channel types besides webhook (ADR-0014).
const (
	ChannelTypeSlack ChannelType = "slack"
	ChannelTypeEmail ChannelType = "email"
)

// MaxEmailRecipients bounds an email channel's recipients.
const MaxEmailRecipients = 10

// maxEmailAddressLength is the longest address SMTP allows (RFC 5321).
const maxEmailAddressLength = 254

// ValidChannelType reports whether t is a known channel type.
func ValidChannelType(t ChannelType) bool {
	return t == ChannelTypeWebhook || t == ChannelTypeSlack || t == ChannelTypeEmail
}

// ValidSlackWebhookURL accepts only Slack incoming webhooks:
// https://hooks.slack.com/services/...
func ValidSlackWebhookURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "hooks.slack.com" &&
		strings.HasPrefix(u.Path, "/services/") && len(u.Path) > len("/services/") &&
		u.User == nil && u.Fragment == ""
}

// ValidEmailAddress accepts a bare address such as ops@example.com: no
// display name, no line breaks, at most 254 characters.
func ValidEmailAddress(address string) bool {
	if address == "" || len(address) > maxEmailAddressLength || strings.ContainsAny(address, "\r\n<>\" ,") {
		return false
	}
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Name == "" && parsed.Address == address && strings.Contains(address[strings.LastIndex(address, "@")+1:], ".")
}

// ValidRecipients accepts 1 to MaxEmailRecipients distinct valid addresses.
func ValidRecipients(recipients []string) bool {
	if len(recipients) == 0 || len(recipients) > MaxEmailRecipients {
		return false
	}
	seen := make(map[string]bool, len(recipients))
	for _, r := range recipients {
		key := strings.ToLower(r)
		if !ValidEmailAddress(r) || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}
