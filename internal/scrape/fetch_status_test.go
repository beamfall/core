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
		// The body of an error page never hides its status.
		for name, body := range map[string]func(http.ResponseWriter){
			"empty":     func(w http.ResponseWriter) { w.WriteHeader(tc.code) },
			"oversized": func(w http.ResponseWriter) { w.WriteHeader(tc.code); _, _ = w.Write(make([]byte, 4<<10)) },
			"cut off": func(w http.ResponseWriter) {
				w.Header().Set("Content-Length", "100")
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte("short"))
			},
		} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { body(w) }))
			_, _, err := New(WithInsecureLoopback()).FetchDocumentLimited(context.Background(), srv.URL+"/doc", nil, 1<<10, func() error { return nil })
			srv.Close()
			if err == nil {
				t.Fatalf("status %d, %s body: want an error", tc.code, name)
			}
			if got := errors.Is(err, ErrDocumentUnauthorized); got != tc.unauthorized {
				t.Fatalf("status %d, %s body: unauthorized = %v, want %v (%v)", tc.code, name, got, tc.unauthorized, err)
			}
			if got := errors.Is(err, ErrDocumentThrottled); got != tc.throttled {
				t.Fatalf("status %d, %s body: throttled = %v, want %v (%v)", tc.code, name, got, tc.throttled, err)
			}
		}
	}
}
