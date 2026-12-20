package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalizeHeaders(t *testing.T) {
	got, ok := NormalizeHeaders([]RequestHeader{
		{Name: "x-api-key", Value: "k1"},
		{Name: "AUTHORIZATION", Value: "Bearer abc def"},
		{Name: "user-agent", Value: "probe/2"},
	})
	if !ok || len(got) != 3 || got[0].Name != "X-Api-Key" || got[1].Name != "Authorization" || got[1].Value != "Bearer abc def" || got[2].Name != "User-Agent" {
		t.Fatalf("NormalizeHeaders() = %+v, %v", got, ok)
	}
	if empty, ok := NormalizeHeaders(nil); !ok || empty == nil || len(empty) != 0 {
		t.Errorf("NormalizeHeaders(nil) = %v, %v; want an empty list", empty, ok)
	}

	eleven := make([]RequestHeader, 11)
	for i := range eleven {
		eleven[i] = RequestHeader{Name: "X-H" + string(rune('a'+i)), Value: "v"}
	}
	for name, headers := range map[string][]RequestHeader{
		"too many":        eleven,
		"empty name":      {{Name: "", Value: "v"}},
		"space in name":   {{Name: "X Key", Value: "v"}},
		"colon in name":   {{Name: "X-Key:", Value: "v"}},
		"long name":       {{Name: strings.Repeat("x", 65), Value: "v"}},
		"empty value":     {{Name: "X-Key", Value: ""}},
		"long value":      {{Name: "X-Key", Value: strings.Repeat("v", 1025)}},
		"newline":         {{Name: "X-Key", Value: "a\r\nX-Evil: 1"}},
		"non-ASCII":       {{Name: "X-Key", Value: "ключ"}},
		"leading space":   {{Name: "X-Key", Value: " v"}},
		"duplicate":       {{Name: "X-Key", Value: "a"}, {Name: "x-key", Value: "b"}},
		"host":            {{Name: "host", Value: "evil.example"}},
		"accept-encoding": {{Name: "Accept-Encoding", Value: "gzip"}},
		"te":              {{Name: "TE", Value: "trailers"}},
	} {
		if _, ok := NormalizeHeaders(headers); ok {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRequestHeaderValueIsNotSerialized(t *testing.T) {
	data, err := json.Marshal(Monitor{Headers: []RequestHeader{{Name: "Authorization", Value: "Bearer s3cret"}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "s3cret") || !strings.Contains(string(data), `"headers":[{"name":"Authorization"}]`) {
		t.Errorf("monitor JSON = %s", data)
	}
}

func TestValidMethod(t *testing.T) {
	for method, want := range map[string]bool{"GET": true, "HEAD": true, "get": false, "POST": false, "": false} {
		if ValidMethod(method) != want {
			t.Errorf("ValidMethod(%q) = %v", method, !want)
		}
	}
}
