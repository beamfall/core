package plugin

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

var (
	cloudMetadataIPv6Prefix = netip.MustParsePrefix("fd00:ec2::/32")
	thisNetworkPrefix       = netip.MustParsePrefix("0.0.0.0/8")
	sharedPrefix            = netip.MustParsePrefix("100.64.0.0/10")
	ipv6SiteLocalPrefix     = netip.MustParsePrefix("fec0::/10")
	ipv4CompatiblePrefix    = netip.MustParsePrefix("::/96")

	registryNeverRoutablePrefixes = func() []netip.Prefix {
		raw := []string{
			"192.0.0.0/24", "192.0.2.0/24", "192.31.196.0/24", "192.52.193.0/24",
			"192.88.99.0/24", "192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24",
			"203.0.113.0/24", "240.0.0.0/4",
			"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "100:0:0:1::/64", "2001::/23",
			"2001:db8::/32", "2002::/16", "2620:4f:8000::/48", "3fff::/20", "5f00::/16",
		}
		prefixes := make([]netip.Prefix, len(raw))
		for i, value := range raw {
			prefixes[i] = netip.MustParsePrefix(value)
		}
		return prefixes
	}()
)

type (
	registryDialDeadlineKey struct{}
	registryAllowLocalKey   struct{}
)

func withAllowLocalRegistry(ctx context.Context, allow bool) context.Context {
	if !allow {
		return ctx
	}
	return context.WithValue(ctx, registryAllowLocalKey{}, true)
}

func registryAllowLocalFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	allow, _ := ctx.Value(registryAllowLocalKey{}).(bool)
	return allow
}

type registrySSRFTransport struct {
	public http.RoundTripper
	local  http.RoundTripper
}

func (t registrySSRFTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errors.New("plugin registry HTTP request requires a URL")
	}
	scheme := strings.ToLower(strings.TrimSpace(req.URL.Scheme))
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported plugin registry scheme %q", req.URL.Scheme)
	}
	// net/http detaches shared dials from request cancellation and deadlines,
	// but carries context values. Preserve the absolute limit for failover.
	if deadline, ok := req.Context().Deadline(); ok {
		req = req.WithContext(context.WithValue(req.Context(), registryDialDeadlineKey{}, deadline))
	}
	// Use strictly segregated connection pools for remote-only vs allowLocal
	// requests so a connection opened under AllowLocal=true can never be reused
	// by a request with AllowLocal=false (even if one is still in flight).
	if registryAllowLocalFromContext(req.Context()) {
		return t.local.RoundTrip(req)
	}
	return t.public.RoundTrip(req)
}

func (t registrySSRFTransport) closeLocalIdleConnections() {
	if closer, ok := t.local.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (t registrySSRFTransport) CloseIdleConnections() {
	if closer, ok := t.public.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
	t.closeLocalIdleConnections()
}

func newSafeRegistryHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	publicTransport := http.DefaultTransport.(*http.Transport).Clone()
	publicTransport.Proxy = nil
	publicTransport.DialContext = safeRegistryDialContextWithPolicy(dialer, net.DefaultResolver, false)

	localTransport := http.DefaultTransport.(*http.Transport).Clone()
	localTransport.Proxy = nil
	localTransport.DialContext = safeRegistryDialContextWithPolicy(dialer, net.DefaultResolver, true)

	return &http.Client{
		Transport: registrySSRFTransport{
			public: publicTransport,
			local:  localTransport,
		},
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type hostIPResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

func registryDialBudget(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Value(registryDialDeadlineKey{}).(time.Time)
	if timeout > 0 {
		limit := time.Now().Add(timeout)
		if !ok || limit.Before(deadline) {
			deadline, ok = limit, true
		}
	}
	if ok {
		return context.WithDeadline(ctx, deadline)
	}
	return context.WithCancel(ctx)
}

func safeRegistryDialContext(dialer *net.Dialer, resolver hostIPResolver) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialRegistryWithPolicy(ctx, dialer, resolver, registryAllowLocalFromContext(ctx), network, addr)
	}
}

func safeRegistryDialContextWithPolicy(dialer *net.Dialer, resolver hostIPResolver, allowLocal bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialRegistryWithPolicy(ctx, dialer, resolver, allowLocal, network, addr)
	}
}

func dialRegistryWithPolicy(ctx context.Context, dialer *net.Dialer, resolver hostIPResolver, allowLocal bool, network, addr string) (net.Conn, error) {
	ctx, cancel := registryDialBudget(ctx, dialer.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid plugin registry address %q: %w", addr, err)
	}
	if port == "" {
		return nil, errors.New("plugin registry address requires a port")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if !isAllowedRegistryIP(ip, allowLocal) {
			return nil, fmt.Errorf("plugin registry target IP %s is blocked", ip.String())
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	addrs, err := resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve plugin registry host %q: %w", host, err)
	}
	allowed := make([]netip.Addr, 0, len(addrs))
	for _, resolved := range addrs {
		ip, ok := netip.AddrFromSlice(resolved.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if !isAllowedRegistryIP(ip, allowLocal) {
			return nil, fmt.Errorf("plugin registry host %q resolved to blocked IP %s", host, ip.String())
		}
		allowed = append(allowed, ip)
	}
	if len(allowed) == 0 {
		return nil, fmt.Errorf("resolve plugin registry host %q: no usable IP addresses", host)
	}
	var lastErr error
	for i, ip := range allowed {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Redistribute unused time after a fast failure. Only the connect
		// attempt is bounded here, never a successful connection's reads.
		attempt := ctx
		var stop context.CancelFunc
		remaining := len(allowed) - i
		if deadline, ok := ctx.Deadline(); ok && remaining > 1 {
			attempt, stop = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(remaining))
		}
		conn, dialErr := dialer.DialContext(attempt, network, net.JoinHostPort(ip.String(), port))
		if stop != nil {
			stop()
		}
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

func isRefusedRegistryIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.IsUnspecified() || thisNetworkPrefix.Contains(ip) ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return true
	}
	if cloudMetadataIPv6Prefix.Contains(ip) ||
		sharedPrefix.Contains(ip) ||
		ipv6SiteLocalPrefix.Contains(ip) {
		return true
	}
	if ipv4CompatiblePrefix.Contains(ip) && !ip.IsLoopback() {
		return true
	}
	for _, prefix := range registryNeverRoutablePrefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}

func isLocalRegistryClass(ip netip.Addr) bool {
	return ip.IsLoopback() || ip.IsPrivate()
}

func isAllowedRegistryIP(ip netip.Addr, allowLocal bool) bool {
	ip = ip.WithZone("").Unmap()
	if isRefusedRegistryIP(ip) {
		return false
	}
	if isLocalRegistryClass(ip) {
		return allowLocal
	}
	return true
}
