package httptransport

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/askii12/api-observatory/internal/metrics"
)

// Rate-limit scopes (ADR-0015), also the values of the metric's label.
const (
	scopeKey  = "key"
	scopeIP   = "ip"
	scopeAuth = "auth"
)

const (
	// maxBuckets bounds the clients tracked per scope.
	maxBuckets = 100_000
	// sweepInterval is how often full (idle) buckets are dropped.
	sweepInterval = time.Minute
)

// Rate is a token bucket's refill rate, per second, and its capacity.
type Rate struct {
	PerSecond float64
	Burst     int
}

// RateLimitConfig sets the three limits of ADR-0015 and the proxies whose
// X-Forwarded-For is believed.
type RateLimitConfig struct {
	Key, IP, Auth  Rate
	TrustedProxies TrustedProxies
}

// RateLimiter enforces ADR-0015 in one API process. A nil *RateLimiter
// limits nothing, so it can be passed around when limits are off.
type RateLimiter struct {
	key, ip, auth *buckets
	proxies       TrustedProxies
	limited       *prometheus.CounterVec
}

// NewRateLimiter creates the limiter and registers its metric with
// registerer (nil: not exported).
func NewRateLimiter(config RateLimitConfig, registerer prometheus.Registerer) *RateLimiter {
	l := &RateLimiter{
		key:     newBuckets(config.Key, time.Now),
		ip:      newBuckets(config.IP, time.Now),
		auth:    newBuckets(config.Auth, time.Now),
		proxies: config.TrustedProxies,
		limited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: metrics.Namespace,
			Subsystem: "http",
			Name:      "rate_limited_total",
			Help:      "Requests refused with 429, by rate-limit scope (key, ip, auth).",
		}, []string{"scope"}),
	}
	for _, scope := range []string{scopeKey, scopeIP, scopeAuth} {
		l.limited.WithLabelValues(scope)
	}
	if registerer != nil {
		registerer.MustRegister(l.limited)
	}
	return l
}

// Open limits an open route per client IP.
func (l *RateLimiter) Open(next http.HandlerFunc) http.HandlerFunc {
	if l == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, wait := l.ip.take(l.proxies.ClientKey(r)); !ok {
			l.refuse(w, r, scopeIP, wait)
			return
		}
		next(w, r)
	}
}

// allowAuth reports whether the client may try to authenticate: its bucket
// of failed attempts is not empty. It takes no token.
func (l *RateLimiter) allowAuth(w http.ResponseWriter, r *http.Request) bool {
	if l == nil {
		return true
	}
	if ok, wait := l.auth.check(l.proxies.ClientKey(r)); !ok {
		l.refuse(w, r, scopeAuth, wait)
		return false
	}
	return true
}

// authFailed charges a failed authentication to the client.
func (l *RateLimiter) authFailed(r *http.Request) {
	if l != nil {
		l.auth.take(l.proxies.ClientKey(r))
	}
}

// allowKey takes a token from the key's bucket, answering 429 if empty.
func (l *RateLimiter) allowKey(w http.ResponseWriter, r *http.Request, keyID string) bool {
	if l == nil {
		return true
	}
	if ok, wait := l.key.take(keyID); !ok {
		l.refuse(w, r, scopeKey, wait)
		return false
	}
	return true
}

func (l *RateLimiter) refuse(w http.ResponseWriter, r *http.Request, scope string, wait time.Duration) {
	l.limited.WithLabelValues(scope).Inc()
	trace.SpanFromContext(r.Context()).SetAttributes(attribute.String("rate_limit.scope", scope))
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(wait)))
	writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
}

// retryAfterSeconds rounds up to whole seconds, at least 1.
func retryAfterSeconds(wait time.Duration) int {
	return max(1, int(math.Ceil(wait.Seconds())))
}

// buckets are the token buckets of one scope, by client.
type buckets struct {
	rate  float64 // tokens per second
	burst float64
	now   func() time.Time

	mu        sync.Mutex
	clients   map[string]*bucket
	lastSweep time.Time
}

type bucket struct {
	tokens float64
	at     time.Time
}

func newBuckets(r Rate, now func() time.Time) *buckets {
	return &buckets{
		rate:      r.PerSecond,
		burst:     float64(max(r.Burst, 1)),
		now:       now,
		clients:   make(map[string]*bucket),
		lastSweep: now(),
	}
}

// take takes a token from client's bucket. When it is empty, it returns
// false and how long until a token is available.
func (b *buckets) take(client string) (bool, time.Duration) {
	return b.use(client, true)
}

// check reports whether client's bucket has a token, taking none.
func (b *buckets) check(client string) (bool, time.Duration) {
	return b.use(client, false)
}

func (b *buckets) use(client string, take bool) (bool, time.Duration) {
	now := b.now()
	b.mu.Lock()
	defer b.mu.Unlock()

	if now.Sub(b.lastSweep) >= sweepInterval {
		b.sweep(now)
	}

	c, ok := b.clients[client]
	if !ok {
		if len(b.clients) >= maxBuckets {
			// Full: new clients wait for the sweep (ADR-0015).
			return false, b.lastSweep.Add(sweepInterval).Sub(now)
		}
		c = &bucket{tokens: b.burst, at: now}
		if !take {
			// An unknown client has a full bucket; nothing to store.
			return true, 0
		}
		b.clients[client] = c
	}

	b.refill(c, now)
	if c.tokens < 1 {
		return false, b.wait(c)
	}
	if take {
		c.tokens--
	}
	return true, 0
}

func (b *buckets) refill(c *bucket, now time.Time) {
	if elapsed := now.Sub(c.at); elapsed > 0 {
		c.tokens = min(b.burst, c.tokens+elapsed.Seconds()*b.rate)
	}
	c.at = now
}

// wait is how long until c holds one token.
func (b *buckets) wait(c *bucket) time.Duration {
	if b.rate <= 0 {
		return sweepInterval
	}
	return time.Duration((1 - c.tokens) / b.rate * float64(time.Second))
}

// sweep drops buckets that have refilled: they hold no information.
func (b *buckets) sweep(now time.Time) {
	for client, c := range b.clients {
		b.refill(c, now)
		if c.tokens >= b.burst {
			delete(b.clients, client)
		}
	}
	b.lastSweep = now
}
