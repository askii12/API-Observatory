package httptransport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// RequestIDHeader carries the request ID in requests and responses.
const RequestIDHeader = "X-Request-ID"

// A client-supplied request ID is reused only if it is short and contains
// only safe characters: it ends up in logs and response headers.
var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

type loggerContextKey struct{}

type requestInfoContextKey struct{}

// requestInfo collects what inner middleware learns about a request for the
// record RequestLogger writes when it completes.
type requestInfo struct {
	apiKeyID  string
	requestID string
}

// setAPIKeyID records the authenticated key for the request log record.
func setAPIKeyID(ctx context.Context, id string) {
	if info, ok := ctx.Value(requestInfoContextKey{}).(*requestInfo); ok {
		info.apiKeyID = id
	}
}

// RequestLogger assigns each request an ID, makes a logger carrying that ID
// available to handlers through LoggerFromContext, and logs one record per
// completed request.
//
// The record contains the method, path, matched route, status, duration and
// response size. Query strings and headers are not logged: they may contain
// credentials. Health checks are logged at debug level, so frequent probes
// from an orchestrator do not flood the logs.
func RequestLogger(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()

		requestID := r.Header.Get(RequestIDHeader)
		if !requestIDPattern.MatchString(requestID) {
			requestID = newRequestID()
		}

		w.Header().Set(RequestIDHeader, requestID)

		requestLogger := logger.With("request_id", requestID)
		// Set when Trace runs before this middleware and tracing is enabled;
		// links log records to the trace.
		if spanContext := trace.SpanContextFromContext(r.Context()); spanContext.IsValid() {
			requestLogger = requestLogger.With("trace_id", spanContext.TraceID().String())
		}
		info := &requestInfo{requestID: requestID}
		ctx := context.WithValue(r.Context(), loggerContextKey{}, requestLogger)
		r = r.WithContext(context.WithValue(ctx, requestInfoContextKey{}, info))

		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)

		level := slog.LevelInfo
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			level = slog.LevelDebug
		}

		requestLogger.LogAttrs(
			r.Context(),
			level,
			"http request",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			// Set by ServeMux on the request it received, so r must be the
			// same value that was passed to next.
			slog.String("route", r.Pattern),
			slog.Int("status", recorder.status),
			slog.Int64("duration_ms", time.Since(started).Milliseconds()),
			slog.Int64("bytes", recorder.bytes),
			// Empty (dropped) for unauthenticated requests.
			apiKeyAttr(info.apiKeyID),
		)
	})
}

func apiKeyAttr(id string) slog.Attr {
	if id == "" {
		return slog.Attr{}
	}
	return slog.String("api_key_id", id)
}

// LoggerFromContext returns the request-scoped logger set by RequestLogger,
// or slog.Default() outside of it (for example, in handler unit tests).
func LoggerFromContext(ctx context.Context) *slog.Logger {
	if logger, ok := ctx.Value(loggerContextKey{}).(*slog.Logger); ok {
		return logger
	}

	return slog.Default()
}

func newRequestID() string {
	var b [16]byte
	// crypto/rand.Read never returns an error since Go 1.24.
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// statusRecorder captures the status code and body size of a response.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(status int) {
	if !r.wroteHeader {
		r.status = status
		r.wroteHeader = true
	}

	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}
