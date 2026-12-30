package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGraphQLGzipCompressionMiddleware(t *testing.T) {
	t.Parallel()
	payload := `{"data":{"ok":true,"padding":"` + strings.Repeat("beamfall-", 32) + `"}}`
	srv := New(nil, nil, nil, nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, payload)
	}), nil, nil, nil)

	t.Run("compresses when Accept-Encoding includes gzip", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/graphql", strings.NewReader(`{"query":"{ ok }"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "deflate, gzip")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		if got := rec.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
			t.Fatalf("Vary = %q, want Accept-Encoding", got)
		}
		zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatalf("gzip.NewReader: %v", err)
		}
		defer zr.Close()
		plain, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("decompress: %v", err)
		}
		if string(plain) != payload {
			t.Fatalf("body = %q, want %q", plain, payload)
		}
	})

	t.Run("skips compression without gzip or when q=0", func(t *testing.T) {
		for _, enc := range []string{"", "gzip;q=0"} {
			req := httptest.NewRequest(http.MethodPost, "/api/graphql", strings.NewReader(`{"query":"{ ok }"}`))
			req.Header.Set("Content-Type", "application/json")
			if enc != "" {
				req.Header.Set("Accept-Encoding", enc)
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%q: status = %d, want 200", enc, rec.Code)
			}
			if got := rec.Header().Get("Content-Encoding"); got != "" {
				t.Fatalf("%q: Content-Encoding = %q, want empty", enc, got)
			}
			if got := rec.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
				t.Fatalf("%q: Vary = %q, want Accept-Encoding", enc, got)
			}
			if rec.Body.String() != payload {
				t.Fatalf("%q: body = %q, want %q", enc, rec.Body.String(), payload)
			}
		}
	})
}
