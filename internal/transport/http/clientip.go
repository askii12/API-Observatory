package httptransport

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// TrustedProxies are the addresses whose X-Forwarded-For header is believed
// (ADR-0015). Empty: the header is ignored.
type TrustedProxies []netip.Prefix

// ParseTrustedProxies reads a comma-separated list of addresses and CIDR
// ranges, such as "10.0.0.5, 192.168.0.0/16".
func ParseTrustedProxies(value string) (TrustedProxies, error) {
	var proxies TrustedProxies
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			prefix, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("%q is not an address or CIDR range", item)
			}
			proxies = append(proxies, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("%q is not an address or CIDR range", item)
		}
		addr = addr.Unmap()
		proxies = append(proxies, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return proxies, nil
}

func (t TrustedProxies) trusts(addr netip.Addr) bool {
	for _, prefix := range t {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// ClientIP is the address of the client: the connection's address, or, if
// that is a trusted proxy, the last address in X-Forwarded-For that is not
// a trusted proxy. A missing or malformed header falls back to the
// connection. The zero Addr means the address is unknown.
func (t TrustedProxies) ClientIP(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remote, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	remote = remote.Unmap().WithZone("")
	if !t.trusts(remote) {
		return remote
	}

	// Several headers are one list, in order (RFC 9110).
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return remote
		}
		hop = hop.Unmap().WithZone("")
		if !t.trusts(hop) {
			return hop
		}
	}
	return remote
}

// ClientKey is the client's rate-limit key: an IPv4 address, or the /64
// network of an IPv6 one, since a host usually has a whole /64.
func (t TrustedProxies) ClientKey(r *http.Request) string {
	addr := t.ClientIP(r)
	switch {
	case !addr.IsValid():
		return "unknown"
	case addr.Is4():
		return addr.String()
	default:
		prefix, _ := addr.Prefix(64)
		return prefix.String()
	}
}
