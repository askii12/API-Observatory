package domain

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNormalizeTags(t *testing.T) {
	got, ok := NormalizeTags([]string{"team:payments", "env/prod", "tier-1", "a.b_c"})
	if !ok || !slices.Equal(got, []string{"a.b_c", "env/prod", "team:payments", "tier-1"}) {
		t.Errorf("got %v, %v", got, ok)
	}
	if got, ok := NormalizeTags(nil); !ok || got == nil || len(got) != 0 {
		t.Errorf("nil: got %#v, %v; want empty, not nil", got, ok)
	}
	for name, tags := range map[string][]string{
		"upper case": {"Prod"},
		"empty":      {""},
		"space":      {"a b"},
		"leading -":  {"-prod"},
		"leading :":  {":prod"},
		"non-ascii":  {"прод"},
		"too long":   {strings.Repeat("a", MaxTagLength+1)},
		"duplicate":  {"prod", "prod"},
		"too many":   {"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"},
	} {
		if _, ok := NormalizeTags(tags); ok {
			t.Errorf("%s: accepted %v", name, tags)
		}
	}
	if _, ok := NormalizeTags([]string{strings.Repeat("a", MaxTagLength)}); !ok {
		t.Error("rejected a tag of the maximum length")
	}
}

func TestNormalizeStatusGroup(t *testing.T) {
	s := func(v string) *string { return &v }
	if got, ok := NormalizeStatusGroup(s("  API  ")); !ok || *got != "API" {
		t.Errorf("got %v, %v", got, ok)
	}
	for _, blank := range []*string{nil, s(""), s("   ")} {
		if got, ok := NormalizeStatusGroup(blank); !ok || got != nil {
			t.Errorf("blank: got %v, %v", got, ok)
		}
	}
	if _, ok := NormalizeStatusGroup(s(strings.Repeat("ж", MaxStatusGroupLength))); !ok {
		t.Error("rejected 60 characters")
	}
	if _, ok := NormalizeStatusGroup(s(strings.Repeat("ж", MaxStatusGroupLength+1))); ok {
		t.Error("accepted 61 characters")
	}
}

func TestStatusPageOrdersByGroup(t *testing.T) {
	s := func(v string) *string { return &v }
	page := BuildStatusPage([]PublicMonitor{
		{ID: "1", Name: "zeta"},
		{ID: "2", Name: "Search", Group: s("Website")},
		{ID: "3", Name: "alpha"},
		{ID: "4", Name: "Payments", Group: s("API")},
		{ID: "5", Name: "Auth", Group: s("api")},
		{ID: "6", Name: "Billing", Group: s("API")},
	}, nil, nil, time.Now())

	var got []string
	for _, m := range page.Monitors {
		group := "-"
		if m.Group != nil {
			group = *m.Group
		}
		got = append(got, group+"/"+m.Name)
	}
	// "API" and "api" are different groups; fold order puts them together,
	// exact order decides between them.
	want := []string{"API/Billing", "API/Payments", "api/Auth", "Website/Search", "-/alpha", "-/zeta"}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}
