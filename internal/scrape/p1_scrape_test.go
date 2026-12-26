package scrape

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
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
	synctest.Test(t, func(t *testing.T) {
		engine := New()
		start := time.Now()
		specs := []plugin.ScraperSpec{
			{ID: "scraper-a", Endpoint: "https://api.example.com/v1", MinRequestIntervalMS: 100},
			{ID: "scraper-b", Endpoint: "https://api.example.com/v2", MinRequestIntervalMS: 100},
		}

		// The first request goes at once; later waiters on different scraper
		// IDs sharing the origin go one interval apart in arrival order.
		turns := make(chan int, 4)
		for i := range 4 {
			go func() {
				if err := engine.waitTurn(t.Context(), specs[i%2]); err != nil {
					t.Errorf("waiter %d: %v", i, err)
				}
				turns <- i
			}()
			synctest.Wait()
		}
		for want := range 4 {
			if got := <-turns; got != want {
				t.Fatalf("turn %d went to waiter %d, want FIFO order", want, got)
			}
			if got := time.Since(start); got != time.Duration(want)*100*time.Millisecond {
				t.Fatalf("turn %d at %v, want one interval apart", want, got)
			}
		}
	})
}

// Cancelled waiters, including the one next in line, leave no gap behind.
func TestWaitTurnCancelledWaitersReturnTheirSlots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		engine := New()
		spec := plugin.ScraperSpec{ID: "scraper-a", Endpoint: "https://api.example.com", MinRequestIntervalMS: 100}
		start := time.Now()
		if err := engine.waitTurn(t.Context(), spec); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancelled := make(chan error, 5)
		wait := func(ctx context.Context, done chan<- error) {
			go func() { done <- engine.waitTurn(ctx, spec) }()
			synctest.Wait()
		}
		for range 3 {
			wait(ctx, cancelled)
		}
		live := make(chan error, 1)
		wait(t.Context(), live)
		for range 2 {
			wait(ctx, cancelled)
		}
		cancel()
		for range 5 {
			if err := <-cancelled; !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled waiter = %v, want context.Canceled", err)
			}
		}

		if err := <-live; err != nil {
			t.Fatal(err)
		}
		if got := time.Since(start); got != 100*time.Millisecond {
			t.Fatalf("live waiter went at %v, want 100ms", got)
		}
		if err := engine.waitTurn(t.Context(), spec); err != nil {
			t.Fatal(err)
		}
		if got := time.Since(start); got != 200*time.Millisecond {
			t.Fatalf("next request went at %v, want 200ms", got)
		}

		// A request that is already cancelled does not take a free slot.
		time.Sleep(100 * time.Millisecond)
		if err := engine.waitTurn(ctx, spec); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled request = %v, want context.Canceled", err)
		}
		if err := engine.waitTurn(t.Context(), spec); err != nil {
			t.Fatal(err)
		}
		if got := time.Since(start); got != 300*time.Millisecond {
			t.Fatalf("request after a cancelled one went at %v, want 300ms", got)
		}
	})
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
