package domain

import (
	"net/textproto"
	"strings"
)

// Request method and headers of a check (ADR-0021).

const (
	MethodGet  = "GET"
	MethodHead = "HEAD"

	MaxRequestHeaders    = 10
	MaxHeaderNameLength  = 64
	MaxHeaderValueLength = 1024
)

// RequestHeader is a header a check sends. Its value is write-only: it is
// never serialized, so API responses, the audit log and logs carry only
// the name.
type RequestHeader struct {
	Name  string `json:"name"`
	Value string `json:"-"`
}

// ValidMethod reports whether a check may use method.
func ValidMethod(method string) bool {
	return method == MethodGet || method == MethodHead
}

// reservedHeaders are set by the probe or the transport.
var reservedHeaders = map[string]bool{
	"Host": true, "Content-Length": true, "Transfer-Encoding": true, "Connection": true,
	"Keep-Alive": true, "Upgrade": true, "Te": true, "Trailer": true,
	"Proxy-Authorization": true, "Proxy-Connection": true,
	// The body assertion needs the body as sent (ADR-0019).
	"Accept-Encoding": true,
}

// NormalizeHeaders puts names in canonical form and checks every rule;
// ok is false if any header breaks one. It never returns nil.
func NormalizeHeaders(headers []RequestHeader) (normalized []RequestHeader, ok bool) {
	if len(headers) > MaxRequestHeaders {
		return nil, false
	}
	normalized = make([]RequestHeader, 0, len(headers))
	seen := make(map[string]bool, len(headers))
	for _, h := range headers {
		if !validHeaderName(h.Name) || !validHeaderValue(h.Value) {
			return nil, false
		}
		name := textproto.CanonicalMIMEHeaderKey(h.Name)
		if reservedHeaders[name] || seen[name] {
			return nil, false
		}
		seen[name] = true
		normalized = append(normalized, RequestHeader{Name: name, Value: h.Value})
	}
	return normalized, true
}

// CanonicalHeaderName is the form NormalizeHeaders stores.
func CanonicalHeaderName(name string) string {
	return textproto.CanonicalMIMEHeaderKey(name)
}

// validHeaderName: an RFC 9110 token of at most MaxHeaderNameLength bytes.
func validHeaderName(name string) bool {
	if name == "" || len(name) > MaxHeaderNameLength {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !isAlnum && !strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)) {
			return false
		}
	}
	return true
}

// validHeaderValue: visible ASCII and spaces, no space at either end.
func validHeaderValue(value string) bool {
	if value == "" || len(value) > MaxHeaderValueLength || value[0] == ' ' || value[len(value)-1] == ' ' {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
	}
	return true
}
