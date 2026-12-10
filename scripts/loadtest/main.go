// Command loadtest sends a constant request rate to the API and reports
// latency percentiles per endpoint.
//
// The load is open-loop: requests start on a fixed schedule whether or not
// earlier ones have finished, so a slow server shows up as higher latency
// instead of quietly lowering the rate (coordinated omission). When
// -max-in-flight requests are already waiting, new ones are skipped and
// counted: the server cannot keep up with the rate.
//
// It creates its own disabled monitors (the worker never probes them),
// optionally fills them with synthetic probe results directly in the
// database, and deletes them at the end, which also deletes their results.
//
// Usage: go run ./scripts/loadtest -rate 200 -duration 30s
// See scripts/README.md.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

type options struct {
	baseURL       string
	rate          int
	duration      time.Duration
	monitors      int
	results       int
	databaseURL   string
	maxInFlight   int
	timeout       time.Duration
	keepMonitors  bool
	allowNonLocal bool
	apiKey        string
}

func main() {
	var opts options
	flag.StringVar(&opts.baseURL, "url", "http://localhost:8080", "API base URL")
	flag.IntVar(&opts.rate, "rate", 100, "requests per second")
	flag.DurationVar(&opts.duration, "duration", 30*time.Second, "how long to send requests")
	flag.IntVar(&opts.monitors, "monitors", 20, "monitors to create for the test")
	flag.IntVar(&opts.results, "results", 0, "synthetic probe results per monitor over the last 24h (needs -database-url)")
	flag.StringVar(&opts.databaseURL, "database-url", "", "database of the API under test, used only to insert -results")
	flag.IntVar(&opts.maxInFlight, "max-in-flight", 256, "requests allowed to wait at once; more are skipped")
	flag.DurationVar(&opts.timeout, "timeout", 5*time.Second, "per-request timeout")
	flag.BoolVar(&opts.keepMonitors, "keep", false, "keep the created monitors and results")
	flag.BoolVar(&opts.allowNonLocal, "allow-non-local", false, "allow a -url that is not localhost")
	flag.StringVar(&opts.apiKey, "api-key", os.Getenv("OBSERVATORY_API_KEY"), "admin API key (default $OBSERVATORY_API_KEY); it creates and deletes monitors")
	flag.Parse()

	if err := run(opts); err != nil {
		fmt.Fprintln(os.Stderr, "loadtest:", err)
		os.Exit(1)
	}
}

func run(opts options) error {
	if err := validate(opts); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	client := &http.Client{
		Timeout: opts.timeout,
		Transport: &http.Transport{
			MaxIdleConns:        opts.maxInFlight,
			MaxIdleConnsPerHost: opts.maxInFlight,
		},
	}
	api := apiClient{base: strings.TrimRight(opts.baseURL, "/"), http: client, apiKey: opts.apiKey}

	runID := fmt.Sprintf("loadtest-%d", time.Now().Unix())
	ids, err := api.createMonitors(ctx, runID, opts.monitors)
	// Created monitors are deleted even if a later step fails.
	if !opts.keepMonitors {
		defer func() {
			// Not ctx: cleanup must also run after Ctrl+C.
			cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			deleted := api.deleteMonitors(cleanupCtx, ids)
			fmt.Printf("\nDeleted %d of %d test monitors.\n", deleted, len(ids))
		}()
	}
	if err != nil {
		return err
	}
	fmt.Printf("Created %d disabled monitors (%s).\n", len(ids), runID)

	if opts.results > 0 {
		if err := seedResults(ctx, opts.databaseURL, ids, opts.results); err != nil {
			return err
		}
		fmt.Printf("Inserted %d probe results per monitor.\n", opts.results)
	}

	fmt.Printf("Sending %d req/s for %s to %s...\n", opts.rate, opts.duration, api.base)
	stats := generateLoad(ctx, api, ids, opts)
	stats.print(os.Stdout, opts)

	return nil
}

func validate(opts options) error {
	switch {
	case opts.rate <= 0, opts.monitors <= 0, opts.maxInFlight <= 0, opts.duration <= 0:
		return errors.New("-rate, -monitors, -max-in-flight and -duration must be positive")
	case opts.results < 0:
		return errors.New("-results must not be negative")
	case opts.results > 0 && opts.databaseURL == "":
		return errors.New("-results needs -database-url")
	case opts.apiKey == "":
		return errors.New("-api-key or OBSERVATORY_API_KEY is required: create one with \"api create-key -name loadtest -role admin\"")
	}

	parsed, err := url.Parse(opts.baseURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid -url %q", opts.baseURL)
	}
	// A load test against someone else's deployment is an attack.
	host := parsed.Hostname()
	if host != "localhost" && host != "127.0.0.1" && host != "::1" && !opts.allowNonLocal {
		return fmt.Errorf("-url host %q is not localhost; pass -allow-non-local for your own test environment", host)
	}

	return nil
}

// endpoint is one kind of request in the mix.
type endpoint struct {
	name   string
	weight int
	path   func(monitorID string) string
}

// The mix approximates a dashboard: monitor pages are read more often than
// the list.
var endpoints = []endpoint{
	{name: "GET /api/v1/monitors", weight: 2, path: func(string) string { return "/api/v1/monitors" }},
	{name: "GET /api/v1/monitors/{id}", weight: 3, path: func(id string) string { return "/api/v1/monitors/" + id }},
	{name: "GET /api/v1/monitors/{id}/results", weight: 3, path: func(id string) string { return "/api/v1/monitors/" + id + "/results?limit=50" }},
	{name: "GET /api/v1/monitors/{id}/analytics", weight: 2, path: func(id string) string { return "/api/v1/monitors/" + id + "/analytics" }},
}

func pickEndpoint() endpoint {
	total := 0
	for _, e := range endpoints {
		total += e.weight
	}
	n := rand.IntN(total)
	for _, e := range endpoints {
		if n < e.weight {
			return e
		}
		n -= e.weight
	}
	return endpoints[len(endpoints)-1]
}

func generateLoad(ctx context.Context, api apiClient, ids []string, opts options) *stats {
	stats := newStats()
	slots := make(chan struct{}, opts.maxInFlight)

	ticker := time.NewTicker(time.Second / time.Duration(opts.rate))
	defer ticker.Stop()
	deadline := time.After(opts.duration)

	var wg sync.WaitGroup
	started := time.Now()

loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-deadline:
			break loop
		case <-ticker.C:
			select {
			case slots <- struct{}{}:
			default:
				stats.skip()
				continue
			}

			e := pickEndpoint()
			id := ids[rand.IntN(len(ids))]
			wg.Go(func() {
				defer func() { <-slots }()
				status, latency, err := api.get(ctx, e.path(id))
				stats.record(e.name, status, latency, err)
			})
		}
	}

	wg.Wait()
	stats.elapsed = time.Since(started)
	return stats
}

type apiClient struct {
	base   string
	http   *http.Client
	apiKey string
}

// newRequest builds an authenticated request to the API.
func (c apiClient) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	return req, nil
}

func (c apiClient) get(ctx context.Context, path string) (status int, latency time.Duration, err error) {
	req, err := c.newRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return 0, 0, err
	}

	started := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, time.Since(started), err
	}
	// Reading the body is part of the latency the client sees, and lets
	// the connection be reused.
	_, err = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	return resp.StatusCode, time.Since(started), err
}

func (c apiClient) createMonitors(ctx context.Context, runID string, count int) ([]string, error) {
	ids := make([]string, 0, count)
	for i := range count {
		body, _ := json.Marshal(map[string]any{
			"name":             fmt.Sprintf("%s-%03d", runID, i),
			"url":              "https://example.com/",
			"interval_seconds": 60,
			"timeout_ms":       5000,
			"enabled":          false,
		})

		req, err := c.newRequest(ctx, http.MethodPost, "/api/v1/monitors", bytes.NewReader(body))
		if err != nil {
			return ids, err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.http.Do(req)
		if err != nil {
			return ids, fmt.Errorf("create monitor: %w", err)
		}

		var created struct {
			ID string `json:"id"`
		}
		decodeErr := json.NewDecoder(resp.Body).Decode(&created)
		resp.Body.Close()

		if resp.StatusCode != http.StatusCreated || decodeErr != nil || created.ID == "" {
			return ids, fmt.Errorf("create monitor: status %d", resp.StatusCode)
		}
		ids = append(ids, created.ID)
	}
	return ids, nil
}

func (c apiClient) deleteMonitors(ctx context.Context, ids []string) int {
	deleted := 0
	for _, id := range ids {
		req, err := c.newRequest(ctx, http.MethodDelete, "/api/v1/monitors/"+id, nil)
		if err != nil {
			continue
		}
		resp, err := c.http.Do(req)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK {
			deleted++
		}
	}
	return deleted
}

// seedResults inserts synthetic probe results for the test monitors only,
// spread evenly over the last 24 hours, about 10% of them failures.
func seedResults(ctx context.Context, databaseURL string, ids []string, perMonitor int) error {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	const query = `
		INSERT INTO probe_results (monitor_id, status, status_code, latency_ms, error_message, checked_at)
		SELECT
			$1::uuid,
			CASE WHEN n % 10 = 0 THEN 'failure' ELSE 'success' END,
			CASE WHEN n % 10 = 0 THEN 503 ELSE 200 END,
			50 + (n * 37) % 400,
			CASE WHEN n % 10 = 0 THEN 'unexpected status code 503' END,
			now() - (n * (interval '24 hours' / $2))
		FROM generate_series(1, $2::int) AS n`

	for _, id := range ids {
		if _, err := db.ExecContext(ctx, query, id, perMonitor); err != nil {
			return fmt.Errorf("insert probe results: %w", err)
		}
	}
	return nil
}

type stats struct {
	mu        sync.Mutex
	latencies map[string][]time.Duration
	statuses  map[string]map[int]int
	errors    map[string]int
	skipped   int
	elapsed   time.Duration
}

func newStats() *stats {
	return &stats{
		latencies: map[string][]time.Duration{},
		statuses:  map[string]map[int]int{},
		errors:    map[string]int{},
	}
}

func (s *stats) record(name string, status int, latency time.Duration, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err != nil {
		s.errors[name]++
		return
	}
	s.latencies[name] = append(s.latencies[name], latency)
	if s.statuses[name] == nil {
		s.statuses[name] = map[int]int{}
	}
	s.statuses[name][status]++
}

func (s *stats) skip() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skipped++
}

func (s *stats) print(w io.Writer, opts options) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "endpoint\trequests\tp50\tp95\tp99\tmax\tnon-2xx\terrors\t")

	var all []time.Duration
	totalRequests, totalBad, totalErrors := 0, 0, 0
	for _, e := range endpoints {
		latencies := s.latencies[e.name]
		all = append(all, latencies...)

		bad := 0
		for status, count := range s.statuses[e.name] {
			if status < 200 || status > 299 {
				bad += count
			}
		}
		requests := len(latencies) + s.errors[e.name]
		totalRequests += requests
		totalBad += bad
		totalErrors += s.errors[e.name]

		fmt.Fprintf(tw, "%s\t%d\t%s\t%d\t%d\t\n", e.name, requests, percentiles(latencies), bad, s.errors[e.name])
	}
	fmt.Fprintf(tw, "all\t%d\t%s\t%d\t%d\t\n", totalRequests, percentiles(all), totalBad, totalErrors)
	tw.Flush()

	achieved := float64(totalRequests) / s.elapsed.Seconds()
	fmt.Fprintf(w, "\nTarget %d req/s, achieved %.1f req/s over %s.", opts.rate, achieved, s.elapsed.Round(time.Millisecond))
	if s.skipped > 0 {
		fmt.Fprintf(w, " Skipped %d requests: %d were already waiting, the server is not keeping up.", s.skipped, opts.maxInFlight)
	}
	fmt.Fprintln(w)
}

// percentiles formats p50, p95, p99 and max as tab-separated cells.
func percentiles(latencies []time.Duration) string {
	if len(latencies) == 0 {
		return "-\t-\t-\t-"
	}
	sorted := slices.Clone(latencies)
	slices.Sort(sorted)

	at := func(p float64) time.Duration {
		return sorted[int(p*float64(len(sorted)-1))]
	}
	format := func(d time.Duration) string {
		return fmt.Sprintf("%.1fms", float64(d.Microseconds())/1000)
	}

	return strings.Join([]string{
		format(at(0.50)), format(at(0.95)), format(at(0.99)), format(sorted[len(sorted)-1]),
	}, "\t")
}
