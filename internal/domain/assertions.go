package domain

import (
	"slices"
	"unicode/utf8"
)

// Response assertions (ADR-0019). The database enforces the same limits.
const (
	MaxExpectedStatusCodes = 10
	MinStatusCode          = 100
	MaxStatusCode          = 599
	MaxBodyContainsLength  = 256 // characters
)

// NormalizeStatusCodes sorts codes and drops duplicates; ok is false when
// there are too many or one is out of range. The result is never nil, so
// it encodes as [].
func NormalizeStatusCodes(codes []int) (normalized []int, ok bool) {
	normalized = slices.Clone(codes)
	if normalized == nil {
		normalized = []int{}
	}
	slices.Sort(normalized)
	normalized = slices.Compact(normalized)
	if len(normalized) > MaxExpectedStatusCodes {
		return nil, false
	}
	for _, code := range normalized {
		if code < MinStatusCode || code > MaxStatusCode {
			return nil, false
		}
	}
	return normalized, true
}

// ValidBodyContains reports whether text can be a body assertion: 1 to
// MaxBodyContainsLength characters, matched as given.
func ValidBodyContains(text string) bool {
	n := utf8.RuneCountInString(text)
	return utf8.ValidString(text) && n >= 1 && n <= MaxBodyContainsLength
}

// StatusExpected reports whether a response status passes: one of expected,
// or 200–399 when expected is empty.
func StatusExpected(code int, expected []int) bool {
	if len(expected) == 0 {
		return code >= 200 && code < 400
	}
	return slices.Contains(expected, code)
}
