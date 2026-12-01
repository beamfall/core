package scrape

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestFetchDocumentLimitedClassifiesRefusals proves a caller can tell a
// directory refusing its key (401/403) from one throttling it (429) and from
// any other failure (CORE-3005).
func TestFetchDocumentLimitedClassifiesRefusals(t *testing.T) {
	for _, tc := range []struct {
		code         int
		unauthorized bool
		throttled    bool
	}{
		{http.StatusUnauthorized, true, false},
		{http.StatusForbidden, true, false},
		{http.StatusTooManyRequests, false, true},
		{http.StatusServiceUnavailable, false, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.code)
		}))
		_, _, err := New(WithInsecureLoopback()).FetchDocumentLimited(context.Background(), srv.URL+"/doc", nil, 1<<10, func() error { return nil })
		srv.Close()
		if err == nil {
			t.Fatalf("status %d: want an error", tc.code)
		}
		if got := errors.Is(err, ErrDocumentUnauthorized); got != tc.unauthorized {
			t.Fatalf("status %d: unauthorized = %v, want %v (%v)", tc.code, got, tc.unauthorized, err)
		}
		if got := errors.Is(err, ErrDocumentThrottled); got != tc.throttled {
			t.Fatalf("status %d: throttled = %v, want %v (%v)", tc.code, got, tc.throttled, err)
		}
	}
}
