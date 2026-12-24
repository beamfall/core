package scrape

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
)

type stubConfigSource struct {
	values map[string]map[string]string
}

func (s stubConfigSource) PluginConfigValues(_ context.Context, pluginID string) (map[string]string, error) {
	return s.values[pluginID], nil
}

func TestLookupDocumentResolvesPluginConfig(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer server.Close()

	engine := New(WithInsecureLoopback(), WithConfigSource(stubConfigSource{
		values: map[string]map[string]string{
			"filmtv": {"lang": "en-US"},
		},
	}))
	spec := plugin.ScraperSpec{
		ID:             "tmdb-tv",
		Kind:           "http-json",
		Endpoint:       server.URL,
		LookupTemplate: "/tv/{id}?language={config.lang}",
	}
	body, err := engine.LookupDocument(context.Background(), spec, "1399", Variables{PluginID: "filmtv"})
	if err != nil {
		t.Fatalf("LookupDocument: %v", err)
	}
	if string(body) != `{"ok":true}` {
		t.Fatalf("body = %q, want ok json", body)
	}
	if gotPath != "/tv/1399?language=en-US" {
		t.Fatalf("request URI = %q, want /tv/1399?language=en-US", gotPath)
	}
}

func TestWaitTurnFIFOSchedulingByOrigin(t *testing.T) {
	engine := New()
	clock := newManualClock()
	engine.clock = clock

	specA := plugin.ScraperSpec{ID: "scraper-a", Endpoint: "https://api.example.com/v1", MinRequestIntervalMS: 100}
	specB := plugin.ScraperSpec{ID: "scraper-b", Endpoint: "https://api.example.com/v2", MinRequestIntervalMS: 100}

	// First request claims t0 immediately.
	if err := engine.waitTurn(context.Background(), specA); err != nil {
		t.Fatalf("first waitTurn: %v", err)
	}

	// Two concurrent waiters on different scraper IDs sharing the same origin
	// reserve t0+100ms and t0+200ms in FIFO order.
	var mu sync.Mutex
	var order []string
	done := make(chan struct{}, 2)

	startWaiter := func(name string, spec plugin.ScraperSpec) {
		go func() {
			if err := engine.waitTurn(context.Background(), spec); err != nil {
				t.Errorf("%s waitTurn: %v", name, err)
			}
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			done <- struct{}{}
		}()
		<-clock.waitCreated
	}

	startWaiter("first", specB)
	startWaiter("second", specA)

	if len(clock.waits) != 2 || clock.waits[0] != 100*time.Millisecond || clock.waits[1] != 200*time.Millisecond {
		t.Fatalf("waits = %v, want [100ms 200ms] FIFO", clock.waits)
	}
	clock.advance(100 * time.Millisecond)
	clock.mu.Lock()
	t0 := clock.timers[0]
	t1 := clock.timers[1]
	clock.mu.Unlock()
	close(t0)
	<-done
	clock.advance(100 * time.Millisecond)
	close(t1)
	<-done

	if len(order) != 2 || order[0] != "first" || order[1] != "second" {
		t.Fatalf("FIFO order = %v, want [first second]", order)
	}
}

func TestFetchDocumentResponseLimitedReturnsNon2xxWithHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "42")
		w.Header().Set("Cache-Control", "max-age=60")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":"slow down"}`)
	}))
	defer server.Close()

	engine := New(WithInsecureLoopback())
	resp, err := engine.FetchDocumentResponseLimited(context.Background(), server.URL+"/search", nil, 1<<20, func() error { return nil })
	if err != nil {
		t.Fatalf("FetchDocumentResponseLimited: %v", err)
	}
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("StatusCode = %d, want 429", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") != "42" || resp.Header.Get("Cache-Control") != "max-age=60" {
		t.Fatalf("headers = %v, want Retry-After=42 and Cache-Control=max-age=60", resp.Header)
	}
	if string(resp.Body) != `{"error":"slow down"}` {
		t.Fatalf("body = %q", resp.Body)
	}
}
