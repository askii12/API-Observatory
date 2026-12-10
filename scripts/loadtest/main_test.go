package main

import (
	"strings"
	"testing"
	"time"
)

func TestPercentiles(t *testing.T) {
	var latencies []time.Duration
	for i := 100; i >= 1; i-- { // unsorted on purpose
		latencies = append(latencies, time.Duration(i)*time.Millisecond)
	}

	got := strings.Split(percentiles(latencies), "\t")
	want := []string{"50.0ms", "95.0ms", "99.0ms", "100.0ms"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("percentiles = %v, want %v", got, want)
			break
		}
	}

	if latencies[0] != 100*time.Millisecond {
		t.Error("percentiles sorted the caller's slice")
	}
	if got := percentiles(nil); got != "-\t-\t-\t-" {
		t.Errorf("percentiles(nil) = %q", got)
	}
}

func TestValidate(t *testing.T) {
	valid := options{baseURL: "http://localhost:8080", rate: 10, duration: time.Second, monitors: 1, maxInFlight: 1, apiKey: "obs_test"}

	tests := []struct {
		name    string
		change  func(*options)
		wantErr string
	}{
		{name: "valid", change: func(*options) {}},
		{name: "loopback IP", change: func(o *options) { o.baseURL = "http://127.0.0.1:18080" }},
		{name: "remote host refused", change: func(o *options) { o.baseURL = "https://api.example.com" }, wantErr: "not localhost"},
		{name: "remote host allowed", change: func(o *options) { o.baseURL = "https://staging.example.com"; o.allowNonLocal = true }},
		{name: "results need database", change: func(o *options) { o.results = 100 }, wantErr: "-database-url"},
		{name: "zero rate", change: func(o *options) { o.rate = 0 }, wantErr: "must be positive"},
		{name: "API key required", change: func(o *options) { o.apiKey = "" }, wantErr: "api create-key"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := valid
			tt.change(&opts)

			err := validate(opts)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("validate() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("validate() error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestPickEndpointFollowsWeights(t *testing.T) {
	counts := map[string]int{}
	const draws = 100_000
	for range draws {
		counts[pickEndpoint().name]++
	}

	total := 0
	for _, e := range endpoints {
		total += e.weight
	}
	for _, e := range endpoints {
		want := float64(e.weight) / float64(total)
		got := float64(counts[e.name]) / draws
		if got < want-0.02 || got > want+0.02 {
			t.Errorf("%s share = %.3f, want about %.3f", e.name, got, want)
		}
	}
}
