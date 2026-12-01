package domain

import "time"

type LatencyBucket struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`

	SampleCount int64 `json:"sample_count"`

	AverageMs float64 `json:"average_ms"`
	MinMs     int64   `json:"min_ms"`
	MaxMs     int64   `json:"max_ms"`

	P50Ms float64 `json:"p50_ms"`
	P95Ms float64 `json:"p95_ms"`
	P99Ms float64 `json:"p99_ms"`
}
