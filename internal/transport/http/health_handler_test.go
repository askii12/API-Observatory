package httptransport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakePinger struct {
	pingFn func(ctx context.Context) error
}

func (f fakePinger) PingContext(ctx context.Context) error {
	return f.pingFn(ctx)
}

func pingerReturning(err error) fakePinger {
	return fakePinger{pingFn: func(context.Context) error { return err }}
}

func serveHealth(t *testing.T, handler http.HandlerFunc, path string) *httptest.ResponseRecorder {
	t.Helper()

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func assertJSONStatus(t *testing.T, rec *httptest.ResponseRecorder, code int, status string) {
	t.Helper()

	if rec.Code != code {
		t.Errorf("status code = %d, want %d", rec.Code, code)
	}

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}

	want := `{"status":"` + status + `"}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}

func TestLiveDoesNotCheckDependencies(t *testing.T) {
	// Even with the database down, the process itself is alive.
	handler := NewHealthHandler(pingerReturning(errors.New("database down")))

	rec := serveHealth(t, handler.Live, "/healthz")

	assertJSONStatus(t, rec, http.StatusOK, "ok")
}

func TestReadyWhenDatabaseResponds(t *testing.T) {
	handler := NewHealthHandler(pingerReturning(nil))

	rec := serveHealth(t, handler.Ready, "/readyz")

	assertJSONStatus(t, rec, http.StatusOK, "ready")
}

func TestNotReadyWhenDatabaseFails(t *testing.T) {
	logger, logs := newJSONLogger(t)
	handler := NewHealthHandler(pingerReturning(errors.New("connection refused")))

	rec := httptest.NewRecorder()
	RequestLogger(logger, http.HandlerFunc(handler.Ready)).ServeHTTP(
		rec,
		httptest.NewRequest(http.MethodGet, "/readyz", nil),
	)

	assertJSONStatus(t, rec, http.StatusServiceUnavailable, "not_ready")

	if strings.Contains(rec.Body.String(), "connection refused") {
		t.Errorf("response body leaks the database error: %s", rec.Body.String())
	}

	record := findRecord(logs(), "readiness check failed")
	if record == nil {
		t.Fatal("failed readiness check was not logged")
	}
	if record["level"] != "WARN" || record["error"] != "connection refused" {
		t.Errorf("record = %v, want WARN with the ping error", record)
	}
}

func TestNotReadyWhenDatabaseHangs(t *testing.T) {
	// A ping that only returns when its context is cancelled, like a
	// connection attempt to a host that drops packets.
	handler := NewHealthHandler(fakePinger{pingFn: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}})
	handler.timeout = 50 * time.Millisecond

	started := time.Now()
	rec := serveHealth(t, handler.Ready, "/readyz")
	elapsed := time.Since(started)

	assertJSONStatus(t, rec, http.StatusServiceUnavailable, "not_ready")

	if elapsed > time.Second {
		t.Errorf("readiness took %s, want it bounded by the 50ms timeout", elapsed)
	}
}

func TestReadinessTimeoutIsApplied(t *testing.T) {
	var deadline time.Time

	handler := NewHealthHandler(fakePinger{pingFn: func(ctx context.Context) error {
		deadline, _ = ctx.Deadline()
		return nil
	}})

	before := time.Now()
	serveHealth(t, handler.Ready, "/readyz")

	if deadline.IsZero() {
		t.Fatal("ping context has no deadline")
	}
	if got := deadline.Sub(before); got > readinessTimeout+time.Second || got <= 0 {
		t.Errorf("ping deadline in %s, want about %s", got, readinessTimeout)
	}
}
