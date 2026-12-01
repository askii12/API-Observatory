package domain

import "time"

type MonitorMetrics struct {
	MonitorID string `json:"monitor_id"`

	From time.Time `json:"from"`
	To   time.Time `json:"to"`

	TotalChecks   int64 `json:"total_checks"`
	SuccessChecks int64 `json:"success_checks"`
	FailedChecks  int64 `json:"failed_checks"`

	SuccessRate *float64 `json:"success_rate"`

	Latency *LatencyMetrics `json:"latency"`
}

type LatencyMetrics struct {
	SampleCount int64   `json:"sample_count"`
	AverageMs   float64 `json:"average_ms"`
	MinMs       int64   `json:"min_ms"`
	MaxMs       int64   `json:"max_ms"`
	P50Ms       float64 `json:"p50_ms"`
	P95Ms       float64 `json:"p95_ms"`
	P99Ms       float64 `json:"p99_ms"`
}
