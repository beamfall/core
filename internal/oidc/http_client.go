package oidc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

var nonPublicOIDCPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),      // Carrier-grade NAT (RFC 6598)
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),       // TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"),      // Benchmarking
	netip.MustParsePrefix("198.51.100.0/24"),    // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),     // TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),        // Reserved
	netip.MustParsePrefix("255.255.255.255/32"), // Limited broadcast
	netip.MustParsePrefix("64:ff9b::/96"),       // NAT64
	netip.MustParsePrefix("100::/64"),           // Discard-only
	netip.MustParsePrefix("2001:2::/48"),        // Benchmarking
	netip.MustParsePrefix("2001:db8::/32"),      // Documentation
	netip.MustParsePrefix("fec0::/10"),          // Deprecated site-local
}

type oidcHostResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// NewHTTPClient returns a hardened HTTP client for OIDC discovery, token
// exchange, and JWKS fetches. It disables environment proxies, refuses redirects,
// and blocks dials to private, link-local, metadata, or special-use IPs unless
// allowInsecureLoopback explicitly permits loopback targets.
func NewHTTPClient(allowInsecureLoopback bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = safeOIDCDialContext(dialer, net.DefaultResolver, allowInsecureLoopback)
	return &http.Client{
		Transport: transport,
		Timeout:   defaultHTTPTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func safeOIDCDialContext(dialer *net.Dialer, resolver oidcHostResolver, allowInsecureLoopback bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid OIDC target address %q: %w", addr, err)
		}
		if port == "" {
			return nil, errors.New("OIDC target address requires a port")
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			ip = ip.Unmap()
			if !isOIDCAllowedIP(host, ip, allowInsecureLoopback) {
				return nil, fmt.Errorf("OIDC target IP %s is blocked by SSRF policy", ip.String())
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
		addrs, err := resolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("resolve OIDC host %q: %w", host, err)
		}
		allowed := make([]netip.Addr, 0, len(addrs))
		for _, resolved := range addrs {
			ip, ok := netip.AddrFromSlice(resolved.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if !isOIDCAllowedIP(host, ip, allowInsecureLoopback) {
				return nil, fmt.Errorf("OIDC host %q resolved to blocked IP %s", host, ip.String())
			}
			allowed = append(allowed, ip)
		}
		if len(allowed) == 0 {
			return nil, fmt.Errorf("resolve OIDC host %q: no usable IP addresses", host)
		}
		var lastErr error
		for _, ip := range allowed {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func isOIDCAllowedIP(host string, ip netip.Addr, allowInsecureLoopback bool) bool {
	ip = ip.Unmap()
	if isPublicOIDCRoutableIP(ip) {
		return true
	}
	if allowInsecureLoopback && ip.IsLoopback() {
		lowerHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
		if lowerHost == "localhost" {
			return true
		}
		if parsed, err := netip.ParseAddr(lowerHost); err == nil && parsed.Unmap().IsLoopback() {
			return true
		}
	}
	return false
}

func isPublicOIDCRoutableIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsPrivate() || ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, prefix := range nonPublicOIDCPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
