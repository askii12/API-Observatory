package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

const maxResponseBodyBytes = 64 * 1024

type Engine interface {
	Check(ctx context.Context, monitor domain.Monitor) domain.ProbeResult
}

type HTTPProbe struct {
	SafeHTTP
}

func NewHTTPProbe(resolver IPResolver) *HTTPProbe {
	return &HTTPProbe{SafeHTTP: *NewSafeHTTP(resolver)}
}

func (p *HTTPProbe) Check(
	ctx context.Context,
	monitor domain.Monitor,
) domain.ProbeResult {
	startedAt := time.Now()

	result := domain.ProbeResult{
		MonitorID: monitor.ID,
		Status:    domain.ProbeStatusFailure,
		CheckedAt: startedAt.UTC(),
	}

	if monitor.TimeoutMs <= 0 {
		return failedResult(result, "monitor timeout must be positive")
	}

	checkCtx, cancel := context.WithTimeout(
		ctx,
		time.Duration(monitor.TimeoutMs)*time.Millisecond,
	)
	defer cancel()
	parsedURL, client, err := p.Client(
		checkCtx,
		monitor.URL,
		time.Duration(monitor.TimeoutMs)*time.Millisecond,
	)
	if err != nil {
		result.LatencyMs = time.Since(startedAt).Milliseconds()
		result.CheckedAt = time.Now().UTC()
		return failedResult(result, err.Error())
	}

	request, err := http.NewRequestWithContext(
		checkCtx,
		http.MethodGet,
		parsedURL.String(),
		nil,
	)
	if err != nil {
		return failedResult(result, fmt.Sprintf("create HTTP request: %v", withoutURL(err)))
	}

	request.Header.Set("User-Agent", "API-Observatory/1.0")
	request.Header.Set("Accept-Encoding", "identity")

	response, err := client.Do(request)
	if err != nil {
		result.LatencyMs = time.Since(startedAt).Milliseconds()
		result.CheckedAt = time.Now().UTC()

		return failedResult(
			result,
			fmt.Sprintf("HTTP request failed: %v", withoutURL(err)),
		)
	}
	result.LatencyMs = time.Since(startedAt).Milliseconds()
	result.CheckedAt = time.Now().UTC()
	defer response.Body.Close()

	// Read at most 64 KiB + 1 byte. The body is not needed for
	// availability checks, but bounded reading avoids unbounded downloads.
	_, _ = io.Copy(
		io.Discard,
		io.LimitReader(response.Body, maxResponseBodyBytes+1),
	)

	if err := checkCtx.Err(); err != nil {
		result.CheckedAt = time.Now().UTC()
		return failedResult(
			result,
			fmt.Sprintf("HTTP probe timed out or was cancelled: %v", err),
		)
	}

	statusCode := response.StatusCode
	result.StatusCode = &statusCode

	if statusCode >= http.StatusOK && statusCode < http.StatusBadRequest {
		result.Status = domain.ProbeStatusSuccess
		return result
	}

	return failedResult(
		result,
		fmt.Sprintf("unexpected HTTP status code: %d", statusCode),
	)
}

func failedResult(
	result domain.ProbeResult,
	message string,
) domain.ProbeResult {
	result.Status = domain.ProbeStatusFailure
	result.ErrorMessage = &message
	return result
}

// withoutURL drops the request URL from errors that quote it.
//
// net/http and net/url wrap errors in *url.Error, whose message repeats the
// whole URL: `Get "https://host/path?token=...": dial tcp ...`. Error messages
// are stored with every failed probe result, so a secret in the query string
// would be copied into the result history and outlive a URL change made to
// rotate it. The monitor's URL is known anyway; the cause is what matters.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}
