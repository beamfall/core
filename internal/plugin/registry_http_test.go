package plugin

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestRegistryDialFallbackWithinRequestDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	var stalled atomic.Bool
	dialer := &net.Dialer{Timeout: 10 * time.Second, ControlContext: func(ctx context.Context, _, addr string, _ syscall.RawConn) error {
		if strings.HasPrefix(addr, "127.0.0.2:") {
			<-ctx.Done()
			stalled.Store(errors.Is(ctx.Err(), context.DeadlineExceeded))
			return ctx.Err()
		}
		return nil
	}}
	client := newSafeRegistryHTTPClient(2 * time.Second)
	transport := client.Transport.(registrySSRFTransport).local.(*http.Transport)
	defer client.Transport.(registrySSRFTransport).CloseIdleConnections()
	transport.DialContext = safeRegistryDialContextWithPolicy(dialer, staticHostIPResolver{
		"registry.test": {{IP: net.ParseIP("127.0.0.2")}, {IP: net.ParseIP("127.0.0.1")}},
	}, true)
	req, err := http.NewRequestWithContext(withAllowLocalRegistry(t.Context(), true), http.MethodGet, strings.Replace(server.URL, "127.0.0.1", "registry.test", 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if !stalled.Load() || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("primary stalled=%t, fallback status=%d", stalled.Load(), resp.StatusCode)
	}
}

type registryLookupFunc func(context.Context, string) ([]net.IPAddr, error)

func (f registryLookupFunc) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return f(ctx, host)
}

func TestRegistryDialBoundsResolution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lookups := 0
		dial := safeRegistryDialContext(&net.Dialer{Timeout: time.Second}, registryLookupFunc(func(ctx context.Context, _ string) ([]net.IPAddr, error) {
			lookups++
			<-ctx.Done()
			return nil, ctx.Err()
		}))
		for _, caller := range []time.Duration{3 * time.Second, 500 * time.Millisecond, 0} {
			ctx, cancel := context.WithTimeout(t.Context(), caller)
			start := time.Now()
			_, err := dial(ctx, "tcp", "registry.test:80")
			cancel()
			if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed != min(time.Second, caller) {
				t.Errorf("caller %v: elapsed %v, err %v", caller, elapsed, err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := dial(ctx, "tcp", "registry.test:80"); !errors.Is(err, context.Canceled) || lookups != 2 {
			t.Fatalf("lookups=%d, err=%v", lookups, err)
		}
	})
}

func TestRegistryDialChecksAllAnswersFirst(t *testing.T) {
	dialer := &net.Dialer{ControlContext: func(context.Context, string, string, syscall.RawConn) error {
		t.Error("opened socket before validating all addresses")
		return errors.New("unexpected dial")
	}}
	dial := safeRegistryDialContext(dialer, staticHostIPResolver{"registry.test": {{IP: net.ParseIP("127.0.0.1")}, {IP: net.ParseIP("169.254.169.254")}}})
	if _, err := dial(withAllowLocalRegistry(t.Context(), true), "tcp", "registry.test:80"); err == nil || !strings.Contains(err.Error(), "blocked IP") {
		t.Fatalf("expected blocked IP, got %v", err)
	}
	// Without allowLocal, loopback/private resolved from a hostname must be blocked.
	dialLocal := safeRegistryDialContext(dialer, staticHostIPResolver{"registry.test": {{IP: net.ParseIP("127.0.0.1")}}})
	if _, err := dialLocal(t.Context(), "tcp", "registry.test:80"); err == nil || !strings.Contains(err.Error(), "blocked IP") {
		t.Fatalf("expected remote registry to block loopback IP, got %v", err)
	}
}

func TestIsAllowedRegistryIPTwoTier(t *testing.T) {
	refused := []string{
		"0.0.0.0",
		"0.1.2.3",
		"100.64.0.1",
		"169.254.169.254",
		"224.0.0.1",
		"240.0.0.1",
		"::",
		"::7f00:1",
		"64:ff9b::127.0.0.1",
		"fe80::1",
		"fec0::1",
		"ff02::1",
		"fd00:ec2::254",
	}
	for _, raw := range refused {
		ip := netip.MustParseAddr(raw)
		if isAllowedRegistryIP(ip, false) {
			t.Errorf("isAllowedRegistryIP(%s, false) = true, want false", raw)
		}
		if isAllowedRegistryIP(ip, true) {
			t.Errorf("isAllowedRegistryIP(%s, true) = true, want false", raw)
		}
	}

	local := []string{"127.0.0.1", "10.0.0.5", "192.168.1.10", "::1", "fd00::1"}
	for _, raw := range local {
		ip := netip.MustParseAddr(raw)
		if isAllowedRegistryIP(ip, false) {
			t.Errorf("isAllowedRegistryIP(%s, false) = true, want false for remote registry", raw)
		}
		if !isAllowedRegistryIP(ip, true) {
			t.Errorf("isAllowedRegistryIP(%s, true) = false, want true for opted-in local registry", raw)
		}
	}

	if !isAllowedRegistryIP(netip.MustParseAddr("93.184.216.34"), false) {
		t.Error("expected public IPv4 to be allowed")
	}
}

func TestRegistryTransportRequiresExplicitAllowLocalForIPLiteral(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client := newSafeRegistryHTTPClient(2 * time.Second)
	defer client.CloseIdleConnections()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := client.Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected loopback IP literal request without AllowLocal to be blocked")
	} else if !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("expected blocked IP error, got %v", err)
	}

	allowedReq, err := http.NewRequestWithContext(withAllowLocalRegistry(t.Context(), true), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(allowedReq)
	if err != nil {
		t.Fatalf("expected AllowLocal loopback request to succeed, got %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", resp.StatusCode)
	}

	// A subsequent request without AllowLocal must NOT reuse the open local
	// keep-alive connection from the allowLocal pool.
	afterReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp, err := client.Do(afterReq); err == nil {
		_ = resp.Body.Close()
		t.Fatal("expected request without AllowLocal to be blocked instead of reusing local connection")
	} else if !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("expected blocked IP error after AllowLocal request, got %v", err)
	}
}
