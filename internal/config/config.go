// Package config loads and validates process configuration from environment
// variables. It is the only place that reads them.
//
// Loaders take a getenv function instead of calling os.Getenv directly, so
// tests do not depend on the environment of the machine running them. An
// empty value is treated the same as an unset variable.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
	"github.com/askii12/api-observatory/internal/notify"
	"github.com/askii12/api-observatory/internal/retention"
	httptransport "github.com/askii12/api-observatory/internal/transport/http"
	"github.com/askii12/api-observatory/internal/worker"
)

// Log formats accepted by LOG_FORMAT.
const (
	LogFormatText = "text"
	LogFormatJSON = "json"
)

// Log configures the process logger.
type Log struct {
	Level  slog.Level
	Format string // LogFormatText or LogFormatJSON.
}

// API is the configuration of cmd/api.
// Tracing is the OpenTelemetry tracing configuration. Tracing is off unless
// OTEL_EXPORTER_OTLP_ENDPOINT or OTEL_EXPORTER_OTLP_TRACES_ENDPOINT is set.
type Tracing struct {
	Enabled bool
}

type API struct {
	DatabaseURL string
	Log         Log
	HTTP        HTTPServer

	// MetricsAddr is the listen address of the metrics server (/metrics,
	// /healthz), kept off the public API port.
	MetricsAddr string
	// PprofEnabled serves net/http/pprof on the metrics server. Off by
	// default: profiles expose internals and a CPU profile costs CPU.
	PprofEnabled bool

	Tracing Tracing

	AISummaries AISummaries

	// Notify configures Slack and email channels, for test events (ADR-0014).
	Notify Notify

	// RateLimit is nil when RATE_LIMIT_ENABLED=false (ADR-0015).
	RateLimit *httptransport.RateLimitConfig
}

// AISummaries configures AI incident summaries (ADR-0012). Off by default:
// when on, incident data is sent to the Claude API. Credentials come from
// ANTHROPIC_API_KEY, read by the SDK.
type AISummaries struct {
	Enabled bool
	Model   string
}

// HTTPServer holds the HTTP listener address and server timeouts.
type HTTPServer struct {
	Addr              string
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	// WriteTimeout bounds the whole handler, so it must cover the slowest
	// endpoint: analytics over the maximum 7-day range.
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	// ShutdownTimeout is how long in-flight requests may run after shutdown
	// starts.
	ShutdownTimeout time.Duration
}

// Worker is the configuration of cmd/worker.
type Worker struct {
	DatabaseURL string
	Log         Log
	Worker      worker.Config

	// MetricsAddr is the listen address of the metrics server (/metrics,
	// /healthz). It must differ from other processes on the same host.
	MetricsAddr string
	// PprofEnabled serves net/http/pprof on the metrics server; see API.
	PprofEnabled bool

	Tracing Tracing

	// Retention is how long probe results and settled notifications are
	// kept (ADR-0005).
	Retention retention.Config

	// Notify configures Slack and email delivery (ADR-0014).
	Notify Notify
}

// Notify is the SMTP server email channels send through, and the dashboard
// address messages link to. Both processes read it: the worker delivers,
// the API sends test events.
type Notify struct {
	SMTP         notify.SMTPConfig
	DashboardURL string
}

// LoadAPI reads the API configuration. All invalid variables are reported
// together, so a misconfigured deployment can be fixed in one pass.
func LoadAPI(getenv func(string) string) (API, error) {
	l := loader{getenv: getenv}

	cfg := API{
		DatabaseURL: l.required("DATABASE_URL"),
		Log:         l.log(),
		HTTP: HTTPServer{
			Addr:              l.string("HTTP_ADDR", ":8080"),
			ReadHeaderTimeout: l.duration("HTTP_READ_HEADER_TIMEOUT", 5*time.Second),
			ReadTimeout:       l.duration("HTTP_READ_TIMEOUT", 15*time.Second),
			WriteTimeout:      l.duration("HTTP_WRITE_TIMEOUT", 30*time.Second),
			IdleTimeout:       l.duration("HTTP_IDLE_TIMEOUT", 60*time.Second),
			ShutdownTimeout:   l.duration("HTTP_SHUTDOWN_TIMEOUT", 15*time.Second),
		},
		MetricsAddr:  l.address("METRICS_ADDR", ":9101"),
		PprofEnabled: l.bool("PPROF_ENABLED", false),
		Tracing:      l.tracing(),
		AISummaries: AISummaries{
			Enabled: l.bool("AI_SUMMARIES_ENABLED", false),
			Model:   l.string("AI_SUMMARY_MODEL", "claude-opus-5-5"),
		},
		Notify:    l.notify(),
		RateLimit: l.rateLimit(),
	}

	if err := l.err(); err != nil {
		return API{}, fmt.Errorf("invalid API configuration: %w", err)
	}

	return cfg, nil
}

// LoadWorker reads the worker configuration. Defaults come from
// worker.DefaultConfig and the result is checked by worker.Config.Validate,
// so the worker package stays the single source of its own rules.
// defaultWorkerID is used when WORKER_ID is not set.
func LoadWorker(
	getenv func(string) string,
	defaultWorkerID string,
) (Worker, error) {
	l := loader{getenv: getenv}

	defaults := worker.DefaultConfig(defaultWorkerID)

	cfg := Worker{
		DatabaseURL: l.required("DATABASE_URL"),
		Log:         l.log(),
		Worker: worker.Config{
			WorkerID:        l.string("WORKER_ID", defaults.WorkerID),
			Location:        l.string("WORKER_LOCATION", defaults.Location),
			PollInterval:    l.duration("WORKER_POLL_INTERVAL", defaults.PollInterval),
			BatchSize:       l.positiveInt("WORKER_BATCH_SIZE", defaults.BatchSize),
			Concurrency:     l.positiveInt("WORKER_CONCURRENCY", defaults.Concurrency),
			LeaseDuration:   l.duration("WORKER_LEASE_DURATION", defaults.LeaseDuration),
			ShutdownTimeout: l.duration("WORKER_SHUTDOWN_TIMEOUT", defaults.ShutdownTimeout),
		},
		MetricsAddr:  l.address("METRICS_ADDR", ":9102"),
		PprofEnabled: l.bool("PPROF_ENABLED", false),
		Tracing:      l.tracing(),
		Retention: retention.Config{
			ProbeResults:  l.retention("RETENTION_PROBE_RESULTS", retention.DefaultRetention),
			Notifications: l.retention("RETENTION_NOTIFICATIONS", retention.DefaultRetention),
			AuditLog:      l.retention("RETENTION_AUDIT_LOG", retention.DefaultAuditRetention),
		},
		Notify: l.notify(),
	}

	// Invalid variables fall back to their defaults, so Validate can run in
	// any case and its findings are reported together with the parse errors.
	if err := errors.Join(l.err(), cfg.Worker.Validate(), cfg.Retention.Validate()); err != nil {
		return Worker{}, fmt.Errorf("invalid worker configuration: %w", err)
	}

	return cfg, nil
}

// loader reads variables and collects every problem instead of stopping at
// the first one.
type loader struct {
	getenv func(string) string
	errs   []error
}

func (l *loader) err() error {
	return errors.Join(l.errs...)
}

func (l *loader) fail(key string, format string, args ...any) {
	l.errs = append(l.errs, fmt.Errorf("%s: %s", key, fmt.Sprintf(format, args...)))
}

func (l *loader) string(key, fallback string) string {
	if value := l.getenv(key); value != "" {
		return value
	}

	return fallback
}

// tracing enables OpenTelemetry tracing when an OTLP endpoint is configured.
// The exporter and SDK read the standard OTEL_* variables themselves
// (endpoint, headers, OTEL_SERVICE_NAME, OTEL_TRACES_SAMPLER), so only the
// on/off decision is made here.
func (l *loader) tracing() Tracing {
	return Tracing{
		Enabled: l.getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" ||
			l.getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "",
	}
}

// address reads a listen address in host:port form, such as ":9102".
func (l *loader) address(key, fallback string) string {
	value := l.string(key, fallback)

	if _, _, err := net.SplitHostPort(value); err != nil {
		l.fail(key, "must be a host:port address such as :9102, got %q", value)
		return fallback
	}

	return value
}

// required reads a variable that has no default. Its value is never included
// in errors: required variables such as DATABASE_URL may contain secrets.
func (l *loader) required(key string) string {
	value := l.getenv(key)
	if value == "" {
		l.fail(key, "is required")
	}

	return value
}

// log reads LOG_LEVEL (debug, info, warn, error; default info) and
// LOG_FORMAT (text, json; default text).
func (l *loader) log() Log {
	cfg := Log{Level: slog.LevelInfo, Format: LogFormatText}

	if value := l.getenv("LOG_LEVEL"); value != "" {
		if err := cfg.Level.UnmarshalText([]byte(value)); err != nil {
			l.fail("LOG_LEVEL", "must be one of debug, info, warn, error, got %q", value)
			cfg.Level = slog.LevelInfo
		}
	}

	switch value := strings.ToLower(l.getenv("LOG_FORMAT")); value {
	case "":
	case LogFormatText, LogFormatJSON:
		cfg.Format = value
	default:
		l.fail("LOG_FORMAT", "must be text or json, got %q", value)
	}

	return cfg
}

func (l *loader) duration(key string, fallback time.Duration) time.Duration {
	value := l.getenv(key)
	if value == "" {
		return fallback
	}

	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		l.fail(key, "must be a positive duration such as 30s or 1m, got %q", value)
		return fallback
	}

	return parsed
}

// retention reads a duration that may be 0, meaning "keep forever".
func (l *loader) retention(key string, fallback time.Duration) time.Duration {
	value := l.getenv(key)
	if value == "" {
		return fallback
	}

	parsed, err := time.ParseDuration(value)
	if err != nil || parsed < 0 {
		l.fail(key, "must be 0 (keep forever) or a duration such as 720h, got %q", value)
		return fallback
	}

	return parsed
}

func (l *loader) positiveInt(key string, fallback int) int {
	value := l.getenv(key)
	if value == "" {
		return fallback
	}

	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		l.fail(key, "must be a positive integer, got %q", value)
		return fallback
	}

	return parsed
}

func (l *loader) bool(key string, fallback bool) bool {
	value := l.getenv(key)
	if value == "" {
		return fallback
	}

	parsed, err := strconv.ParseBool(value)
	if err != nil {
		l.fail(key, "must be true or false, got %q", value)
		return fallback
	}

	return parsed
}

// notify reads SMTP_* and DASHBOARD_URL (ADR-0014). Without SMTP_HOST email
// is off and the other SMTP variables are ignored. SMTP_PASSWORD is never
// included in errors.
func (l *loader) notify() Notify {
	cfg := Notify{
		SMTP: notify.SMTPConfig{
			Host:     l.getenv("SMTP_HOST"),
			Port:     587,
			Username: l.getenv("SMTP_USERNAME"),
			Password: l.getenv("SMTP_PASSWORD"),
			From:     l.getenv("SMTP_FROM"),
			TLS:      notify.SMTPStartTLS,
		},
		DashboardURL: l.getenv("DASHBOARD_URL"),
	}

	if value := l.getenv("SMTP_PORT"); value != "" {
		port, err := strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			l.fail("SMTP_PORT", "must be a port from 1 to 65535, got %q", value)
		} else {
			cfg.SMTP.Port = port
		}
	}
	switch value := strings.ToLower(l.getenv("SMTP_TLS")); value {
	case "":
	case notify.SMTPStartTLS, notify.SMTPTLS, notify.SMTPNoTLS:
		cfg.SMTP.TLS = value
	default:
		l.fail("SMTP_TLS", "must be starttls, tls or none, got %q", value)
	}
	if cfg.SMTP.Host != "" {
		if !domain.ValidEmailAddress(cfg.SMTP.From) {
			l.fail("SMTP_FROM", "must be an address such as alerts@example.com when SMTP_HOST is set, got %q", cfg.SMTP.From)
		}
		if (cfg.SMTP.Username == "") != (cfg.SMTP.Password == "") {
			l.fail("SMTP_USERNAME", "and SMTP_PASSWORD must be set together")
		}
	}

	if cfg.DashboardURL != "" {
		u, err := url.Parse(cfg.DashboardURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			l.fail("DASHBOARD_URL", "must be an http or https address such as https://observatory.example.com, got %q", cfg.DashboardURL)
			cfg.DashboardURL = ""
		}
	}
	return cfg
}

// rateLimit reads RATE_LIMIT_* and TRUSTED_PROXIES (ADR-0015); nil when
// RATE_LIMIT_ENABLED=false.
func (l *loader) rateLimit() *httptransport.RateLimitConfig {
	proxies, err := httptransport.ParseTrustedProxies(l.getenv("TRUSTED_PROXIES"))
	if err != nil {
		l.fail("TRUSTED_PROXIES", "must be comma-separated addresses or CIDR ranges: %v", err)
	}
	cfg := &httptransport.RateLimitConfig{
		Key: httptransport.Rate{
			PerSecond: l.positiveFloat("RATE_LIMIT_KEY_RPS", 20),
			Burst:     l.positiveInt("RATE_LIMIT_KEY_BURST", 100),
		},
		IP: httptransport.Rate{
			PerSecond: l.positiveFloat("RATE_LIMIT_IP_RPS", 5),
			Burst:     l.positiveInt("RATE_LIMIT_IP_BURST", 30),
		},
		Auth: httptransport.Rate{
			PerSecond: l.positiveFloat("RATE_LIMIT_AUTH_PER_MINUTE", 10) / 60,
			Burst:     l.positiveInt("RATE_LIMIT_AUTH_BURST", 10),
		},
		TrustedProxies: proxies,
	}
	if !l.bool("RATE_LIMIT_ENABLED", true) {
		return nil
	}
	return cfg
}

func (l *loader) positiveFloat(key string, fallback float64) float64 {
	value := l.getenv(key)
	if value == "" {
		return fallback
	}

	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil || parsed <= 0 || math.IsInf(parsed, 0) || math.IsNaN(parsed) {
		l.fail(key, "must be a positive number such as 20 or 0.5, got %q", value)
		return fallback
	}

	return parsed
}
