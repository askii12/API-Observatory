package probe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"
	"time"

	"github.com/askii12/api-observatory/internal/domain"
)

func TestCertificateExpiry(t *testing.T) {
	day := 24 * time.Hour
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	cert := func(d time.Duration) *x509.Certificate { return &x509.Certificate{NotAfter: base.Add(d)} }

	if got := certificateExpiry(nil); got != nil {
		t.Errorf("no TLS: %v", got)
	}
	if got := certificateExpiry(&tls.ConnectionState{}); got != nil {
		t.Errorf("no verified chain: %v", got)
	}

	for _, c := range []struct {
		name   string
		chains [][]*x509.Certificate
		want   time.Time
	}{
		// leaf, intermediate, root: the root does not count.
		{"leaf first", [][]*x509.Certificate{{cert(30 * day), cert(60 * day), cert(day)}}, base.Add(30 * day)},
		{"intermediate first", [][]*x509.Certificate{{cert(60 * day), cert(10 * day), cert(day)}}, base.Add(10 * day)},
		// A self-signed certificate trusted directly is its own chain.
		{"single certificate", [][]*x509.Certificate{{cert(5 * day)}}, base.Add(5 * day)},
		// Cross-signed: the chain through the newer intermediate counts.
		{"best chain", [][]*x509.Certificate{
			{cert(60 * day), cert(3 * day), cert(day)},
			{cert(60 * day), cert(40 * day), cert(day)},
		}, base.Add(40 * day)},
	} {
		got := certificateExpiry(&tls.ConnectionState{VerifiedChains: c.chains})
		if got == nil || !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHTTPProbeRecordsCertificateExpiry(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}

	probe := NewHTTPProbe(fakeResolver{addresses: []netip.Addr{netip.MustParseAddr("93.184.216.34")}})
	probe.rootCAs = x509.NewCertPool()
	probe.rootCAs.AddCert(server.Certificate())
	probe.dialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}

	// The test certificate is valid for example.com. A failed status still
	// came over TLS, so the expiry is recorded.
	result := probe.Check(context.Background(), domain.Monitor{
		ID:        "m",
		URL:       fmt.Sprintf("https://example.com:%s/", serverURL.Port()),
		TimeoutMs: 5000,
	})
	if result.StatusCode == nil || *result.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("result = %+v", result)
	}
	if result.TLSExpiresAt == nil || !result.TLSExpiresAt.Equal(server.Certificate().NotAfter) {
		t.Errorf("tls_expires_at = %v, want %v", result.TLSExpiresAt, server.Certificate().NotAfter)
	}

	// An untrusted certificate fails the check without an expiry.
	probe.rootCAs = x509.NewCertPool()
	result = probe.Check(context.Background(), domain.Monitor{
		ID:        "m",
		URL:       fmt.Sprintf("https://example.com:%s/", serverURL.Port()),
		TimeoutMs: 5000,
	})
	if result.Status != domain.ProbeStatusFailure || result.TLSExpiresAt != nil {
		t.Errorf("untrusted: %+v", result)
	}

	// Plain HTTP has none.
	plain, target, _, _ := newTestProbe(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	if result := plain.Check(context.Background(), domain.Monitor{ID: "m", URL: target, TimeoutMs: 5000}); result.TLSExpiresAt != nil {
		t.Errorf("http: %v", result.TLSExpiresAt)
	}
}
