package httptransport

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/askii12/api-observatory/internal/auth"
	"github.com/askii12/api-observatory/internal/domain"
)

// fakeClock is a settable time source for buckets.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time               { return c.t }
func (c *fakeClock) advance(d time.Duration)      { c.t = c.t.Add(d) }
func newClock() *fakeClock                        { return &fakeClock{t: time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)} }
func withClock(b *buckets, c *fakeClock) *buckets { b.now = c.now; b.lastSweep = c.t; return b }

func TestBucketsRefill(t *testing.T) {
	clock := newClock()
	b := withClock(newBuckets(Rate{PerSecond: 2, Burst: 3}, clock.now), clock)

	for i := range 3 {
		if ok, _ := b.take("a"); !ok {
			t.Fatalf("take %d refused within the burst", i)
		}
	}
	ok, wait := b.take("a")
	if ok || wait != 500*time.Millisecond {
		t.Fatalf("4th take = %v, %s; want refused, 500ms", ok, wait)
	}
	if ok, _ := b.take("b"); !ok {
		t.Error("another client shares the bucket")
	}

	clock.advance(500 * time.Millisecond)
	if ok, _ := b.take("a"); !ok {
		t.Error("no token after the refill")
	}

	// check takes nothing.
	clock.advance(time.Second)
	for range 5 {
		if ok, _ := b.check("a"); !ok {
			t.Fatal("check refused with tokens left")
		}
	}
}

func TestBucketsSweepAndCap(t *testing.T) {
	clock := newClock()
	b := withClock(newBuckets(Rate{PerSecond: 1, Burst: 1}, clock.now), clock)

	b.take("a")
	clock.advance(sweepInterval)
	b.take("b") // sweeps: "a" has refilled
	if _, kept := b.clients["a"]; kept || len(b.clients) != 1 {
		t.Errorf("after the sweep: %v", b.clients)
	}

	// At the cap, a new client waits for the sweep; known ones go on.
	for i := range maxBuckets - 1 {
		b.clients[strconv.Itoa(i)] = &bucket{tokens: 0, at: clock.t}
	}
	if ok, wait := b.take("new"); ok || wait <= 0 || wait > sweepInterval {
		t.Errorf("new client at the cap = %v, %s", ok, wait)
	}
	clock.advance(time.Second)
	if ok, _ := b.take("b"); !ok {
		t.Error("known client refused at the cap")
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	for wait, want := range map[time.Duration]int{0: 1, 100 * time.Millisecond: 1, 1500 * time.Millisecond: 2, 6 * time.Second: 6} {
		if got := retryAfterSeconds(wait); got != want {
			t.Errorf("retryAfterSeconds(%s) = %d, want %d", wait, got, want)
		}
	}
}

func requestFrom(remote string, forwarded ...string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
	r.RemoteAddr = remote
	for _, f := range forwarded {
		r.Header.Add("X-Forwarded-For", f)
	}
	return r
}

func TestClientIP(t *testing.T) {
	proxies, err := ParseTrustedProxies(" 172.30.0.10 , 10.0.0.0/8,")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, remote string
		forwarded    []string
		want         string
	}{
		{"direct", "203.0.113.7:5000", nil, "203.0.113.7"},
		{"untrusted proxy is ignored", "203.0.113.7:5000", []string{"198.51.100.1"}, "203.0.113.7"},
		{"trusted proxy", "172.30.0.10:5000", []string{"198.51.100.1"}, "198.51.100.1"},
		{"spoofed left entry is skipped", "172.30.0.10:5000", []string{"1.2.3.4, 198.51.100.1, 10.1.2.3"}, "198.51.100.1"},
		{"several headers", "172.30.0.10:5000", []string{"1.2.3.4", "198.51.100.1"}, "198.51.100.1"},
		{"malformed header", "172.30.0.10:5000", []string{"198.51.100.1, nonsense"}, "172.30.0.10"},
		{"no header", "172.30.0.10:5000", nil, "172.30.0.10"},
		{"all trusted", "172.30.0.10:5000", []string{"10.0.0.1"}, "172.30.0.10"},
		{"mapped IPv4", "[::ffff:203.0.113.7]:5000", nil, "203.0.113.7"},
	}
	for _, tt := range tests {
		if got := proxies.ClientIP(requestFrom(tt.remote, tt.forwarded...)); got != netip.MustParseAddr(tt.want) {
			t.Errorf("%s: ClientIP = %s, want %s", tt.name, got, tt.want)
		}
	}

	// IPv6 clients are counted by /64.
	a := proxies.ClientKey(requestFrom("[2001:db8:1:2::1]:5000"))
	b := proxies.ClientKey(requestFrom("[2001:db8:1:2:ffff::9]:5000"))
	if a != b || a != "2001:db8:1:2::/64" {
		t.Errorf("ClientKey = %q, %q", a, b)
	}

	if _, err := ParseTrustedProxies("nginx"); err == nil {
		t.Error("ParseTrustedProxies accepted a host name")
	}
}

func TestOpenRouteLimit(t *testing.T) {
	limiter := NewRateLimiter(RateLimitConfig{IP: Rate{PerSecond: 1, Burst: 2}}, nil)
	handler := limiter.Open(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	codes := []int{}
	for range 3 {
		rec := httptest.NewRecorder()
		handler(rec, requestFrom("203.0.113.7:1"))
		codes = append(codes, rec.Code)
		if rec.Code == http.StatusTooManyRequests && (rec.Header().Get("Retry-After") != "1" || rec.Body.String() != "{\"error\":\"rate limit exceeded\"}\n") {
			t.Errorf("429 response: Retry-After %q, body %q", rec.Header().Get("Retry-After"), rec.Body)
		}
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != 429 {
		t.Errorf("codes = %v, want 200 200 429", codes)
	}
	if got := testutil.ToFloat64(limiter.limited.WithLabelValues(scopeIP)); got != 1 {
		t.Errorf("rate_limited_total{scope=ip} = %v", got)
	}

	var off *RateLimiter
	rec := httptest.NewRecorder()
	off.Open(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })(rec, requestFrom("203.0.113.7:1"))
	if rec.Code != http.StatusOK {
		t.Error("a nil limiter limited")
	}
}

func TestAuthenticatorLimits(t *testing.T) {
	repo := &fakeKeyRepo{}
	viewerKey := newKey(t, repo, domain.RoleViewer)
	unknownKey, _, _ := auth.NewKey()
	registry := prometheus.NewRegistry()
	limiter := NewRateLimiter(RateLimitConfig{
		Key:  Rate{PerSecond: 0.001, Burst: 3},
		Auth: Rate{PerSecond: 0.001, Burst: 2},
	}, registry)
	handler := NewAuthenticator(repo, limiter).Require(domain.RoleAdmin, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	call := func(remote, key string) int {
		r := requestFrom(remote)
		r.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec.Code
	}

	// Valid keys never touch the auth bucket; the viewer's 403s are charged
	// to its key: three, then 429.
	got := []int{call("203.0.113.1:1", viewerKey), call("203.0.113.1:1", viewerKey), call("203.0.113.1:1", viewerKey), call("203.0.113.1:1", viewerKey)}
	if got[0] != 403 || got[2] != 403 || got[3] != 429 {
		t.Errorf("valid key: %v, want 403 403 403 429", got)
	}

	// Two failures, then 429 without a lookup, even with a valid key.
	lookups := repo.lookups
	got = []int{call("198.51.100.9:1", unknownKey), call("198.51.100.9:1", "nonsense"), call("198.51.100.9:1", viewerKey)}
	if got[0] != 401 || got[1] != 401 || got[2] != 429 {
		t.Errorf("failures: %v, want 401 401 429", got)
	}
	if repo.lookups != lookups+1 {
		t.Errorf("lookups = %d, want 1 (the unknown key)", repo.lookups-lookups)
	}

	// Another address is unaffected.
	if code := call("198.51.100.10:1", unknownKey); code != 401 {
		t.Errorf("other address: %d", code)
	}
	if got := testutil.ToFloat64(limiter.limited.WithLabelValues(scopeAuth)); got != 1 {
		t.Errorf("rate_limited_total{scope=auth} = %v", got)
	}
}
