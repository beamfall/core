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

var cloudMetadataIPv6Prefix = netip.MustParsePrefix("fd00:ec2::/32")

type registryDialDeadlineKey struct{}

type registrySSRFTransport struct {
	base http.RoundTripper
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
	return t.base.RoundTrip(req)
}

func newSafeRegistryHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = safeRegistryDialContext(dialer, net.DefaultResolver)
	return &http.Client{
		Transport: registrySSRFTransport{base: transport},
		Timeout:   timeout,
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
			if !isAllowedRegistryIP(ip) {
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
			if !isAllowedRegistryIP(ip) {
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
}

func isAllowedRegistryIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if cloudMetadataIPv6Prefix.Contains(ip) {
		return false
	}
	return true
}
