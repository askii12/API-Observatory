package probe

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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

	method := monitor.Method
	if method == "" {
		method = domain.MethodGet
	}
	request, err := http.NewRequestWithContext(
		checkCtx,
		method,
		parsedURL.String(),
		nil,
	)
	if err != nil {
		return failedResult(result, fmt.Sprintf("create HTTP request: %v", withoutURL(err)))
	}

	request.Header.Set("User-Agent", "API-Observatory/1.0")
	request.Header.Set("Accept-Encoding", "identity")
	// The monitor's headers (ADR-0021), validated when saved; a User-Agent
	// among them replaces the default. Their values never go into errors.
	for _, header := range monitor.Headers {
		request.Header.Set(header.Name, header.Value)
	}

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
	result.TLSExpiresAt = certificateExpiry(response.TLS)

	// Read at most 64 KiB + 1 byte: bounded reading avoids unbounded
	// downloads. The body is kept only for a body assertion (ADR-0019),
	// which looks at its first 64 KiB.
	var body []byte
	var readErr error
	if monitor.BodyContains != nil {
		body, readErr = io.ReadAll(io.LimitReader(response.Body, maxResponseBodyBytes))
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBodyBytes+1))
	}

	if err := checkCtx.Err(); err != nil {
		result.CheckedAt = time.Now().UTC()
		return failedResult(
			result,
			fmt.Sprintf("HTTP probe timed out or was cancelled: %v", err),
		)
	}

	statusCode := response.StatusCode
	result.StatusCode = &statusCode

	if !domain.StatusExpected(statusCode, monitor.ExpectedStatusCodes) {
		return failedResult(result, unexpectedStatus(statusCode, monitor.ExpectedStatusCodes))
	}

	// Neither the body nor the expected text goes into the message: it is
	// stored with the result and copied into incidents, notifications and
	// AI summaries (ADR-0019).
	if monitor.BodyContains != nil {
		if readErr != nil {
			return failedResult(result, fmt.Sprintf("read response body: %v", withoutURL(readErr)))
		}
		if !bytes.Contains(body, []byte(*monitor.BodyContains)) {
			return failedResult(result, "response body does not contain the expected text")
		}
	}

	result.Status = domain.ProbeStatusSuccess
	return result
}

// unexpectedStatus names the code, and the expected ones when set.
func unexpectedStatus(code int, expected []int) string {
	if len(expected) == 0 {
		return fmt.Sprintf("unexpected HTTP status code: %d", code)
	}
	codes := make([]string, len(expected))
	for i, c := range expected {
		codes[i] = strconv.Itoa(c)
	}
	return fmt.Sprintf("unexpected HTTP status code: %d (expected %s)", code, strings.Join(codes, ", "))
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

// certificateExpiry is the earliest NotAfter in the certificate chain a
// client relies on (ADR-0017): per verified chain the earliest expiry,
// leaving out the trust anchor, which lives in each client's own store; with
// several chains (cross-signed intermediates) the latest of those, since a
// client can build that chain. Nil without TLS or verified chains.
func certificateExpiry(state *tls.ConnectionState) *time.Time {
	if state == nil {
		return nil
	}
	var best *time.Time
	for _, chain := range state.VerifiedChains {
		certs := chain
		if len(certs) > 1 {
			certs = certs[:len(certs)-1]
		}
		var earliest *time.Time
		for _, cert := range certs {
			if earliest == nil || cert.NotAfter.Before(*earliest) {
				notAfter := cert.NotAfter.UTC()
				earliest = &notAfter
			}
		}
		if earliest != nil && (best == nil || earliest.After(*best)) {
			best = earliest
		}
	}
	return best
}
