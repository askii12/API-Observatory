package config

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/notify"
	"github.com/askii12/api-observatory/internal/retention"
	httptransport "github.com/askii12/api-observatory/internal/transport/http"
	"github.com/askii12/api-observatory/internal/worker"
)

const testDSN = "postgres://user:s3cret@localhost:5432/db"

// env returns a getenv function backed by a map, isolated from the real
// process environment.
func env(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func TestLoadAPIDefaults(t *testing.T) {
	cfg, err := LoadAPI(env(map[string]string{"DATABASE_URL": testDSN}))
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}

	want := API{
		DatabaseURL: testDSN,
		Log:         Log{Level: slog.LevelInfo, Format: LogFormatText},
		HTTP: HTTPServer{
			Addr:              ":8080",
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      30 * time.Second,
			IdleTimeout:       60 * time.Second,
			ShutdownTimeout:   15 * time.Second,
		},
		MetricsAddr: ":9101",
		AISummaries: AISummaries{Model: "claude-opus-5-5"},
		Notify:      defaultNotify,
		RateLimit: &httptransport.RateLimitConfig{
			Key:  httptransport.Rate{PerSecond: 20, Burst: 100},
			IP:   httptransport.Rate{PerSecond: 5, Burst: 30},
			Auth: httptransport.Rate{PerSecond: 10.0 / 60, Burst: 10},
		},
	}

	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("LoadAPI() = %+v, want %+v", cfg, want)
	}
}

func TestLoadAPIOverrides(t *testing.T) {
	cfg, err := LoadAPI(env(map[string]string{
		"DATABASE_URL":             testDSN,
		"HTTP_ADDR":                "127.0.0.1:9000",
		"HTTP_READ_HEADER_TIMEOUT": "2s",
		"HTTP_READ_TIMEOUT":        "10s",
		"HTTP_WRITE_TIMEOUT":       "1m",
		"HTTP_IDLE_TIMEOUT":        "2m",
		"HTTP_SHUTDOWN_TIMEOUT":    "500ms",
		"METRICS_ADDR":             "127.0.0.1:9201",
	}))
	if err != nil {
		t.Fatalf("LoadAPI() error = %v", err)
	}

	want := HTTPServer{
		Addr:              "127.0.0.1:9000",
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      time.Minute,
		IdleTimeout:       2 * time.Minute,
		ShutdownTimeout:   500 * time.Millisecond,
	}

	if cfg.HTTP != want {
		t.Fatalf("LoadAPI().HTTP = %+v, want %+v", cfg.HTTP, want)
	}

	if cfg.MetricsAddr != "127.0.0.1:9201" {
		t.Errorf("MetricsAddr = %q, want 127.0.0.1:9201", cfg.MetricsAddr)
	}
}

func TestLoadAPIRequiresDatabaseURL(t *testing.T) {
	_, err := LoadAPI(env(nil))

	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL: is required") {
		t.Fatalf("LoadAPI() error = %v, want DATABASE_URL is required", err)
	}
}

func TestLoadAPIReportsAllInvalidVariables(t *testing.T) {
	_, err := LoadAPI(env(map[string]string{
		"HTTP_READ_TIMEOUT":     "fast",
		"HTTP_SHUTDOWN_TIMEOUT": "-5s",
		"HTTP_IDLE_TIMEOUT":     "0s",
	}))
	if err == nil {
		t.Fatal("LoadAPI() error = nil, want error")
	}

	for _, want := range []string{
		"DATABASE_URL: is required",
		`HTTP_READ_TIMEOUT: must be a positive duration such as 30s or 1m, got "fast"`,
		`HTTP_SHUTDOWN_TIMEOUT: must be a positive duration such as 30s or 1m, got "-5s"`,
		`HTTP_IDLE_TIMEOUT: must be a positive duration such as 30s or 1m, got "0s"`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("LoadAPI() error = %q, want it to contain %q", err, want)
		}
	}
}

func TestLoadErrorsDoNotLeakDatabaseURL(t *testing.T) {
	_, err := LoadAPI(env(map[string]string{
		"DATABASE_URL":      testDSN,
		"HTTP_READ_TIMEOUT": "invalid",
	}))
	if err == nil {
		t.Fatal("LoadAPI() error = nil, want error")
	}

	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("LoadAPI() error leaks the database password: %v", err)
	}
}

func TestLoadWorkerDefaults(t *testing.T) {
	cfg, err := LoadWorker(env(map[string]string{"DATABASE_URL": testDSN}), "host-42")
	if err != nil {
		t.Fatalf("LoadWorker() error = %v", err)
	}

	want := Worker{
		DatabaseURL: testDSN,
		Log:         Log{Level: slog.LevelInfo, Format: LogFormatText},
		Worker:      worker.DefaultConfig("host-42"),
		MetricsAddr: ":9102",
		Retention:   retention.DefaultConfig(),
		Notify:      defaultNotify,
	}

	if cfg != want {
		t.Fatalf("LoadWorker() = %+v, want %+v", cfg, want)
	}
}

func TestLoadWorkerRejectsInvalidLocation(t *testing.T) {
	_, err := LoadWorker(env(map[string]string{"DATABASE_URL": testDSN, "WORKER_LOCATION": "EU West"}), "host-42")
	if err == nil {
		t.Fatal("LoadWorker() accepted location \"EU West\"")
	}
}

func TestLoadWorkerOverrides(t *testing.T) {
	cfg, err := LoadWorker(env(map[string]string{
		"DATABASE_URL":            testDSN,
		"WORKER_ID":               "worker-a",
		"WORKER_LOCATION":         "eu-west",
		"WORKER_POLL_INTERVAL":    "1s",
		"WORKER_BATCH_SIZE":       "50",
		"WORKER_CONCURRENCY":      "10",
		"WORKER_LEASE_DURATION":   "2m",
		"WORKER_SHUTDOWN_TIMEOUT": "20s",
		"METRICS_ADDR":            "127.0.0.1:9200",
	}), "host-42")
	if err != nil {
		t.Fatalf("LoadWorker() error = %v", err)
	}

	want := worker.Config{
		WorkerID:        "worker-a",
		Location:        "eu-west",
		PollInterval:    time.Second,
		BatchSize:       50,
		Concurrency:     10,
		LeaseDuration:   2 * time.Minute,
		ShutdownTimeout: 20 * time.Second,
	}

	if cfg.Worker != want {
		t.Fatalf("LoadWorker().Worker = %+v, want %+v", cfg.Worker, want)
	}

	if cfg.MetricsAddr != "127.0.0.1:9200" {
		t.Errorf("MetricsAddr = %q, want 127.0.0.1:9200", cfg.MetricsAddr)
	}
}

func TestLoadWorkerReportsAllInvalidVariables(t *testing.T) {
	_, err := LoadWorker(env(map[string]string{
		"DATABASE_URL":       testDSN,
		"WORKER_BATCH_SIZE":  "many",
		"WORKER_CONCURRENCY": "0",
	}), "host-42")
	if err == nil {
		t.Fatal("LoadWorker() error = nil, want error")
	}

	for _, want := range []string{
		`WORKER_BATCH_SIZE: must be a positive integer, got "many"`,
		`WORKER_CONCURRENCY: must be a positive integer, got "0"`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("LoadWorker() error = %q, want it to contain %q", err, want)
		}
	}
}

func TestLoadWorkerAppliesWorkerValidation(t *testing.T) {
	// A positive duration that worker.Config.Validate still rejects.
	_, err := LoadWorker(env(map[string]string{
		"DATABASE_URL":          testDSN,
		"WORKER_LEASE_DURATION": "1ns",
	}), "host-42")

	if err == nil || !strings.Contains(err.Error(), "lease duration") {
		t.Fatalf("LoadWorker() error = %v, want lease duration validation error", err)
	}
}

func TestLoadWorkerReportsParseAndValidationErrorsTogether(t *testing.T) {
	_, err := LoadWorker(env(map[string]string{
		"DATABASE_URL":          testDSN,
		"WORKER_CONCURRENCY":    "0",
		"WORKER_LEASE_DURATION": "1ns",
	}), "host-42")
	if err == nil {
		t.Fatal("LoadWorker() error = nil, want error")
	}

	for _, want := range []string{"WORKER_CONCURRENCY", "lease duration"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("LoadWorker() error = %q, want it to contain %q", err, want)
		}
	}
}

func TestLoadLogConfig(t *testing.T) {
	tests := []struct {
		name   string
		level  string
		format string
		want   Log
	}{
		{"debug text", "debug", "text", Log{Level: slog.LevelDebug, Format: LogFormatText}},
		{"warn json", "warn", "json", Log{Level: slog.LevelWarn, Format: LogFormatJSON}},
		{"case insensitive", "ERROR", "JSON", Log{Level: slog.LevelError, Format: LogFormatJSON}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := LoadAPI(env(map[string]string{
				"DATABASE_URL": testDSN,
				"LOG_LEVEL":    tt.level,
				"LOG_FORMAT":   tt.format,
			}))
			if err != nil {
				t.Fatalf("LoadAPI() error = %v", err)
			}

			if cfg.Log != tt.want {
				t.Fatalf("LoadAPI().Log = %+v, want %+v", cfg.Log, tt.want)
			}
		})
	}
}

func TestLoadLogConfigRejectsInvalidValues(t *testing.T) {
	_, err := LoadWorker(env(map[string]string{
		"DATABASE_URL": testDSN,
		"LOG_LEVEL":    "verbose",
		"LOG_FORMAT":   "xml",
	}), "host-42")
	if err == nil {
		t.Fatal("LoadWorker() error = nil, want error")
	}

	for _, want := range []string{
		`LOG_LEVEL: must be one of debug, info, warn, error, got "verbose"`,
		`LOG_FORMAT: must be text or json, got "xml"`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("LoadWorker() error = %q, want it to contain %q", err, want)
		}
	}
}

func TestLoadWorkerRejectsInvalidMetricsAddr(t *testing.T) {
	_, err := LoadWorker(env(map[string]string{
		"DATABASE_URL": testDSN,
		"METRICS_ADDR": "9102",
	}), "host-42")
	if err == nil || !strings.Contains(err.Error(), "METRICS_ADDR") {
		t.Fatalf("LoadWorker() error = %v, want METRICS_ADDR error", err)
	}
}

func TestLoadTracingConfig(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{name: "off by default", env: map[string]string{}, want: false},
		{name: "OTLP endpoint", env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://jaeger:4318"}, want: true},
		{name: "traces endpoint", env: map[string]string{"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://jaeger:4318/v1/traces"}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.env["DATABASE_URL"] = testDSN

			api, err := LoadAPI(env(tt.env))
			if err != nil {
				t.Fatalf("LoadAPI() error = %v", err)
			}
			wrk, err := LoadWorker(env(tt.env), "host-42")
			if err != nil {
				t.Fatalf("LoadWorker() error = %v", err)
			}

			if api.Tracing.Enabled != tt.want || wrk.Tracing.Enabled != tt.want {
				t.Errorf("Tracing.Enabled = %v (API), %v (worker), want %v", api.Tracing.Enabled, wrk.Tracing.Enabled, tt.want)
			}
		})
	}
}

func TestLoadPprofEnabled(t *testing.T) {
	tests := []struct {
		value   string
		want    bool
		wantErr bool
	}{
		{value: "", want: false},
		{value: "true", want: true},
		{value: "1", want: true},
		{value: "false", want: false},
		{value: "yes", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			vars := map[string]string{"DATABASE_URL": testDSN, "PPROF_ENABLED": tt.value}

			api, apiErr := LoadAPI(env(vars))
			wrk, wrkErr := LoadWorker(env(vars), "host-42")

			if tt.wantErr {
				if apiErr == nil || wrkErr == nil {
					t.Fatalf("errors = %v, %v; want both to reject %q", apiErr, wrkErr, tt.value)
				}
				if !strings.Contains(apiErr.Error(), "PPROF_ENABLED") {
					t.Errorf("error = %v, want it to name PPROF_ENABLED", apiErr)
				}
				return
			}
			if apiErr != nil || wrkErr != nil {
				t.Fatalf("errors = %v, %v", apiErr, wrkErr)
			}
			if api.PprofEnabled != tt.want || wrk.PprofEnabled != tt.want {
				t.Errorf("PprofEnabled = %v (API), %v (worker), want %v", api.PprofEnabled, wrk.PprofEnabled, tt.want)
			}
		})
	}
}

func TestLoadWorkerRetention(t *testing.T) {
	tests := []struct {
		name          string
		results, notf string
		audit         string
		want          retention.Config
		wantErr       string
	}{
		{name: "custom", results: "168h", notf: "48h", audit: "720h", want: retention.Config{ProbeResults: 168 * time.Hour, Notifications: 48 * time.Hour, AuditLog: 720 * time.Hour}},
		{name: "defaults", want: retention.DefaultConfig()},
		{name: "keep forever", results: "0", notf: "0", audit: "0", want: retention.Config{}},
		{name: "negative audit", audit: "-1h", wantErr: "RETENTION_AUDIT_LOG"},
		{name: "shorter than analytics", results: "24h", wantErr: "analytics window"},
		{name: "negative", notf: "-1h", wantErr: "RETENTION_NOTIFICATIONS"},
		{name: "not a duration", results: "30d", wantErr: "RETENTION_PROBE_RESULTS"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := LoadWorker(env(map[string]string{
				"DATABASE_URL":            testDSN,
				"RETENTION_PROBE_RESULTS": tt.results,
				"RETENTION_NOTIFICATIONS": tt.notf,
				"RETENTION_AUDIT_LOG":     tt.audit,
			}), "host-42")

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("LoadWorker() error = %v, want one mentioning %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadWorker() error = %v", err)
			}
			if cfg.Retention != tt.want {
				t.Errorf("Retention = %+v, want %+v", cfg.Retention, tt.want)
			}
		})
	}
}

var defaultNotify = Notify{SMTP: notify.SMTPConfig{Port: 587, TLS: notify.SMTPStartTLS}}

func TestLoadNotify(t *testing.T) {
	vars := map[string]string{
		"DATABASE_URL":  testDSN,
		"SMTP_HOST":     "smtp.example.com",
		"SMTP_PORT":     "465",
		"SMTP_TLS":      "TLS",
		"SMTP_USERNAME": "alerts",
		"SMTP_PASSWORD": "hunter2-secret",
		"SMTP_FROM":     "alerts@example.com",
		"DASHBOARD_URL": "https://observatory.example.com/",
	}
	want := Notify{
		SMTP: notify.SMTPConfig{Host: "smtp.example.com", Port: 465, Username: "alerts", Password: "hunter2-secret",
			From: "alerts@example.com", TLS: notify.SMTPTLS},
		DashboardURL: "https://observatory.example.com/",
	}
	api, err := LoadAPI(env(vars))
	if err != nil || api.Notify != want {
		t.Errorf("LoadAPI().Notify = %+v, %v", api.Notify, err)
	}
	worker, err := LoadWorker(env(vars), "host")
	if err != nil || worker.Notify != want {
		t.Errorf("LoadWorker().Notify = %+v, %v", worker.Notify, err)
	}
}

func TestLoadNotifyRejectsInvalidValues(t *testing.T) {
	_, err := LoadWorker(env(map[string]string{
		"DATABASE_URL":  testDSN,
		"SMTP_HOST":     "smtp.example.com",
		"SMTP_PORT":     "70000",
		"SMTP_TLS":      "ssl",
		"SMTP_FROM":     "Alerts <alerts@example.com>",
		"SMTP_PASSWORD": "hunter2-secret",
		"DASHBOARD_URL": "observatory.example.com",
	}), "host")
	if err == nil {
		t.Fatal("LoadWorker() error = nil")
	}
	for _, key := range []string{"SMTP_PORT", "SMTP_TLS", "SMTP_FROM", "SMTP_USERNAME", "DASHBOARD_URL"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("error leaks the SMTP password: %v", err)
	}

	// Without SMTP_HOST, email is off and SMTP_FROM is not required.
	if _, err := LoadWorker(env(map[string]string{"DATABASE_URL": testDSN, "SMTP_USERNAME": "x"}), "host"); err != nil {
		t.Errorf("no SMTP_HOST: %v", err)
	}
}

func TestLoadRateLimit(t *testing.T) {
	cfg, err := LoadAPI(env(map[string]string{
		"DATABASE_URL":               testDSN,
		"RATE_LIMIT_KEY_RPS":         "0.5",
		"RATE_LIMIT_KEY_BURST":       "3",
		"RATE_LIMIT_AUTH_PER_MINUTE": "30",
		"TRUSTED_PROXIES":            "172.30.0.10, 10.0.0.0/8",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.RateLimit; got.Key != (httptransport.Rate{PerSecond: 0.5, Burst: 3}) ||
		got.Auth.PerSecond != 0.5 || len(got.TrustedProxies) != 2 {
		t.Errorf("RateLimit = %+v", got)
	}

	cfg, err = LoadAPI(env(map[string]string{"DATABASE_URL": testDSN, "RATE_LIMIT_ENABLED": "false"}))
	if err != nil || cfg.RateLimit != nil {
		t.Errorf("disabled: %+v, %v", cfg.RateLimit, err)
	}

	_, err = LoadAPI(env(map[string]string{
		"DATABASE_URL":        testDSN,
		"RATE_LIMIT_IP_RPS":   "0",
		"RATE_LIMIT_IP_BURST": "-1",
		"TRUSTED_PROXIES":     "nginx",
	}))
	for _, key := range []string{"RATE_LIMIT_IP_RPS", "RATE_LIMIT_IP_BURST", "TRUSTED_PROXIES"} {
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}
