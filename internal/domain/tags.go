package domain

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"
)

// Monitor tags and status page group (ADR-0022).

const (
	MaxMonitorTags       = 10
	MaxTagLength         = 32
	MaxStatusGroupLength = 60
	MaxTagFilters        = MaxMonitorTags
)

// ValidTag reports whether tag is 1 to MaxTagLength characters of lower-case
// ASCII letters, digits, '-', '_', '.', ':' and '/', starting with a letter
// or digit.
func ValidTag(tag string) bool {
	if tag == "" || len(tag) > MaxTagLength {
		return false
	}
	for i := 0; i < len(tag); i++ {
		c := tag[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case i > 0 && strings.IndexByte("-_.:/", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// NormalizeTags validates tags and returns them sorted; ok is false for an
// invalid or duplicate tag or more than MaxMonitorTags. Never nil.
func NormalizeTags(tags []string) (normalized []string, ok bool) {
	if len(tags) > MaxMonitorTags {
		return nil, false
	}
	normalized = make([]string, 0, len(tags))
	for _, tag := range tags {
		if !ValidTag(tag) {
			return nil, false
		}
		normalized = append(normalized, tag)
	}
	slices.Sort(normalized)
	if len(slices.Compact(slices.Clone(normalized))) != len(normalized) {
		return nil, false
	}
	return normalized, true
}

// NormalizeStatusGroup trims group; blank means none (nil). ok is false
// when it is longer than MaxStatusGroupLength characters.
func NormalizeStatusGroup(group *string) (normalized *string, ok bool) {
	if group == nil {
		return nil, true
	}
	trimmed := strings.TrimSpace(*group)
	if trimmed == "" {
		return nil, true
	}
	if utf8.RuneCountInString(trimmed) > MaxStatusGroupLength {
		return nil, false
	}
	return &trimmed, true
}

// TagCount is a tag in use and how many monitors have it.
type TagCount struct {
	Tag      string `json:"tag"`
	Monitors int    `json:"monitors"`
}

// MonitorTagLister lists the tags in use, by tag. MonitorRepository
// includes it.
type MonitorTagLister interface {
	ListTags(ctx context.Context) ([]TagCount, error)
}
