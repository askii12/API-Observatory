package probe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// SafeHTTP makes HTTP requests to user-supplied URLs without exposing the
// internal network: it is shared by probes and webhook delivery.
type SafeHTTP struct {
	resolver    IPResolver
	dialContext func(ctx context.Context, network, address string) (net.Conn, error)
	// rootCAs verifies servers' certificates; nil uses the system roots.
	// Tests set it.
	rootCAs *x509.CertPool
}

func NewSafeHTTP(resolver IPResolver) *SafeHTTP {
	if resolver == nil {
		resolver = defaultResolver{}
	}

	dialer := &net.Dialer{}

	return &SafeHTTP{
		resolver:    resolver,
		dialContext: dialer.DialContext,
	}
}

// Client validates rawURL and returns it parsed, with a client that only
// connects to the public addresses the hostname resolved to (so a DNS answer
// cannot change between the check and the connection), uses no proxy, keeps
// no connections and follows no redirects. timeout bounds the TLS handshake
// and the wait for response headers; the caller's context bounds the rest.
// Errors never contain the URL.
func (s *SafeHTTP) Client(
	ctx context.Context,
	rawURL string,
	timeout time.Duration,
) (*url.URL, *http.Client, error) {
	parsedURL, addresses, err := validateTarget(ctx, rawURL, s.resolver)
	if err != nil {
		return nil, nil, err
	}

	transport := &http.Transport{
		Proxy:                 nil,
		DisableKeepAlives:     true,
		DisableCompression:    true,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DialContext: func(
			ctx context.Context,
			network string,
			address string,
		) (net.Conn, error) {
			return s.dialValidatedIP(
				ctx,
				network,
				address,
				parsedURL,
				addresses,
			)
		},
	}

	if s.rootCAs != nil {
		// Only when set: a custom TLS config turns off HTTP/2 by default.
		transport.TLSClientConfig = &tls.Config{RootCAs: s.rootCAs, MinVersion: tls.VersionTLS12}
	}

	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(
			req *http.Request,
			via []*http.Request,
		) error {
			return http.ErrUseLastResponse
		},
	}

	return parsedURL, client, nil
}

func (s *SafeHTTP) dialValidatedIP(
	ctx context.Context,
	network string,
	address string,
	targetURL *url.URL,
	addresses []netip.Addr,
) (net.Conn, error) {
	requestedHost, requestedPort, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid dial address: %w", err)
	}

	targetHost := strings.TrimSuffix(
		strings.ToLower(targetURL.Hostname()),
		".",
	)

	if !strings.EqualFold(
		strings.TrimSuffix(strings.ToLower(requestedHost), "."),
		targetHost,
	) {
		return nil, fmt.Errorf("unexpected dial hostname")
	}

	expectedPort := targetURL.Port()
	if expectedPort == "" {
		if targetURL.Scheme == "https" {
			expectedPort = "443"
		} else {
			expectedPort = "80"
		}
	}

	if requestedPort != expectedPort {
		return nil, fmt.Errorf("unexpected dial port")
	}

	var lastErr error

	for _, ip := range addresses {
		if !isPublicAddress(ip) {
			return nil, fmt.Errorf("refusing to dial a non-public IP address")
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}

		dialAddress := net.JoinHostPort(ip.String(), requestedPort)

		conn, err := s.dialContext(ctx, network, dialAddress)
		if err == nil {
			return conn, nil
		}

		lastErr = err
	}

	if lastErr == nil {
		return nil, fmt.Errorf("no validated IP addresses available")
	}

	return nil, fmt.Errorf("could not connect to validated IP addresses: %w", lastErr)
}
