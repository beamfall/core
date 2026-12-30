package server

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
)

// TestSetCapabilitiesRepublishesHealthWhileServing proves a capability list
// re-published after boot (an operator flip, CAPSTATE-REFRESH-ON-FLIP-1) is what
// /health advertises next, and that publishing while /health is read is race-free.
func TestSetCapabilitiesRepublishesHealthWhileServing(t *testing.T) {
	t.Parallel()
	srv, _, _ := newTestServerWithMetrics(t)
	srv.SetCapabilities([]string{"conversion", "rename"})

	health := func() []any {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		caps, _ := decodeHealth(t, rec.Body.String())["capabilities"].([]any)
		return caps
	}
	if got := health(); !reflect.DeepEqual(got, []any{"conversion", "rename"}) {
		t.Fatalf("boot capabilities = %v", got)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				rec := httptest.NewRecorder()
				srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
			}
		}()
	}
	for j := 0; j < 20; j++ {
		srv.SetCapabilities([]string{"conversion"})
		srv.SetSourceOfferURL("https://example.com/source")
	}
	wg.Wait()

	if got := health(); !reflect.DeepEqual(got, []any{"conversion"}) {
		t.Fatalf("capabilities after re-publish = %v, want [conversion]", got)
	}
}
