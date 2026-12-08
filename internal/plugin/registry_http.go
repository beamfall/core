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

func safeRegistryDialContext(dialer *net.Dialer, resolver hostIPResolver) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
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
