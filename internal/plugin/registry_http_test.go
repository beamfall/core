package plugin

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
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
	transport := client.Transport.(registrySSRFTransport).base.(*http.Transport)
	defer transport.CloseIdleConnections()
	transport.DialContext = safeRegistryDialContext(dialer, staticHostIPResolver{
		"registry.test": {{IP: net.ParseIP("127.0.0.2")}, {IP: net.ParseIP("127.0.0.1")}},
	})
	resp, err := client.Get(strings.Replace(server.URL, "127.0.0.1", "registry.test", 1))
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
	if _, err := dial(t.Context(), "tcp", "registry.test:80"); err == nil || !strings.Contains(err.Error(), "blocked IP") {
		t.Fatalf("expected blocked IP, got %v", err)
	}
}
