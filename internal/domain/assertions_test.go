package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestNormalizeStatusCodes(t *testing.T) {
	if got, ok := NormalizeStatusCodes(nil); !ok || got == nil || len(got) != 0 {
		t.Errorf("nil = %v, %v; want [] and ok", got, ok)
	}
	if got, ok := NormalizeStatusCodes([]int{204, 200, 204}); !ok || !slices.Equal(got, []int{200, 204}) {
		t.Errorf("dedupe = %v, %v", got, ok)
	}
	for _, codes := range [][]int{{99}, {600}, {200, 0}, {100, 101, 102, 103, 200, 201, 202, 203, 204, 205, 206}} {
		if _, ok := NormalizeStatusCodes(codes); ok {
			t.Errorf("%v accepted", codes)
		}
	}
	// Duplicates do not count towards the limit.
	if _, ok := NormalizeStatusCodes([]int{200, 200, 200, 200, 200, 200, 200, 200, 200, 200, 200}); !ok {
		t.Error("eleven copies of one code rejected")
	}
}

func TestValidBodyContains(t *testing.T) {
	for text, want := range map[string]bool{
		"":                       false,
		" ":                      true,
		`"status":"ok"`:          true,
		strings.Repeat("я", 256): true,
		strings.Repeat("a", 257): false,
		"\xff":                   false,
	} {
		if got := ValidBodyContains(text); got != want {
			t.Errorf("ValidBodyContains(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestStatusExpected(t *testing.T) {
	for _, c := range []struct {
		code     int
		expected []int
		want     bool
	}{
		{200, nil, true}, {302, nil, true}, {399, nil, true}, {199, nil, false}, {400, nil, false},
		{204, []int{200, 204}, true}, {200, []int{204}, false}, {401, []int{401}, true}, {302, []int{200}, false},
	} {
		if got := StatusExpected(c.code, c.expected); got != c.want {
			t.Errorf("StatusExpected(%d, %v) = %v, want %v", c.code, c.expected, got, c.want)
		}
	}
}
