package remoteart

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
)

// pngHeader is enough for content sniffing to report image/png.
var pngHeader = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

type stubFetcher struct {
	calls    atomic.Int32
	maxBytes int64
	body     []byte
	err      error
}

func (f *stubFetcher) CheckDocumentURL(u *url.URL) error {
	if strings.HasPrefix(u.Hostname(), "blocked.") {
		return errors.New("refused")
	}
	return nil
}

func (f *stubFetcher) FetchDocumentLimited(_ context.Context, _ string, _ map[string]string, maxBytes int64, admit func() error) ([]byte, *url.URL, error) {
	f.calls.Add(1)
	f.maxBytes = maxBytes
	if err := admit(); err != nil {
		return nil, nil, errors.New("wrapped: " + err.Error())
	}
	if int64(len(f.body)) > maxBytes {
		return nil, nil, errors.New("too large")
	}
	return f.body, nil, f.err
}

func serve(p *Proxy, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	p.Serve(rec, httptest.NewRequest(http.MethodGet, path, nil), strings.TrimPrefix(path, RoutePrefix))
	return rec
}

func TestRegisterHandsOutOpaqueServerPaths(t *testing.T) {
	p := New(&stubFetcher{}, nil)
	path := p.Register(" https://img.example.com/a.jpg#frag ")
	if !strings.HasPrefix(path, RoutePrefix) || strings.Contains(path, "example") || len(path) != len(RoutePrefix)+keyLength {
		t.Fatalf("path = %q", path)
	}
	if again := p.Register("https://img.example.com/a.jpg"); again != path {
		t.Fatalf("same address got %q and %q", path, again)
	}
	for _, refused := range []string{"", "http://img.example.com/a.jpg", "https://blocked.example.com/a.jpg", "file:///etc/passwd", "://"} {
		if got := p.Register(refused); got != "" {
			t.Fatalf("Register(%q) = %q, want refused", refused, got)
		}
	}
}

func TestAllowedMatchesRegisterWithoutRegistering(t *testing.T) {
	p := New(&stubFetcher{}, nil)
	if !p.Allowed(" https://img.example.com/a.jpg#frag ") {
		t.Fatal("Allowed refused an address Register accepts")
	}
	for _, refused := range []string{"", "http://img.example.com/a.jpg", "https://blocked.example.com/a.jpg", "file:///etc/passwd", "://"} {
		if p.Allowed(refused) {
			t.Fatalf("Allowed(%q) = true, want refused", refused)
		}
	}
	if len(p.sources) != 0 {
		t.Fatalf("Allowed registered %d sources", len(p.sources))
	}
	var nilProxy *Proxy
	if nilProxy.Allowed("https://img.example.com/a.jpg") {
		t.Fatal("nil proxy allowed an address")
	}
}

func TestServeCachesAllowedImagesWithSafeHeaders(t *testing.T) {
	fetcher := &stubFetcher{body: pngHeader}
	p := New(fetcher, nil)
	path := p.Register("https://img.example.com/a.png")
	for range 2 {
		rec := serve(p, path)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.Len() != len(pngHeader) {
			t.Fatalf("status %d type %q len %d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
			t.Fatalf("headers = %v", rec.Header())
		}
	}
	if fetcher.calls.Load() != 1 || fetcher.maxBytes != MaxImageBytes {
		t.Fatalf("calls %d maxBytes %d, want one capped fetch", fetcher.calls.Load(), fetcher.maxBytes)
	}
}

func TestServeRefusesUnknownKeysNonImagesAndOversizedBodies(t *testing.T) {
	cases := map[string]*stubFetcher{
		"html":      {body: []byte("<!doctype html><script>alert(1)</script>")},
		"svg":       {body: []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)},
		"oversized": {body: append(append([]byte{}, pngHeader...), make([]byte, MaxImageBytes)...)},
		"upstream":  {err: errors.New("status 500")},
	}
	for name, fetcher := range cases {
		p := New(fetcher, nil)
		if rec := serve(p, p.Register("https://img.example.com/"+name)); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: status %d, want 404", name, rec.Code)
		}
	}
	p := New(&stubFetcher{body: pngHeader}, nil)
	for _, path := range []string{RoutePrefix + strings.Repeat("0", keyLength), RoutePrefix + "../../etc", RoutePrefix} {
		if rec := serve(p, path); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: status %d, want 404", path, rec.Code)
		}
	}
}

func TestServeBudgetRefusalIsRetriedNotCached(t *testing.T) {
	fetcher := &stubFetcher{body: pngHeader}
	now := time.Unix(1_800_000_000, 0)
	p := New(fetcher, func() time.Time { return now })
	for range fetchesPerMin {
		p.fetches = append(p.fetches, now)
	}
	path := p.Register("https://img.example.com/budget.png")
	if rec := serve(p, path); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503 while the budget is spent", rec.Code)
	}
	now = now.Add(2 * time.Minute)
	if rec := serve(p, path); rec.Code != http.StatusOK {
		t.Fatalf("status %d, want the image once the budget refills", rec.Code)
	}
}

// TestPrivateAddressArtworkIsRefused uses the real egress-guarded fetcher: a
// literal private address is refused at registration, and a hostname that
// resolves to loopback is refused at dial, so the local listener never sees a
// request.
func TestPrivateAddressArtworkIsRefused(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(pngHeader)
	}))
	t.Cleanup(srv.Close)
	p := New(scrape.New(), nil)
	for _, literal := range []string{"https://10.0.0.5/a.png", "https://127.0.0.1/a.png", "https://[::1]/a.png", "https://169.254.169.254/latest"} {
		if got := p.Register(literal); got != "" {
			t.Fatalf("Register(%q) = %q, want refused", literal, got)
		}
	}
	listener, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	path := p.Register("https://localhost:" + listener.Port() + "/a.png")
	if path == "" {
		t.Fatal("a hostname address should register; the dial guard refuses it")
	}
	if rec := serve(p, path); rec.Code != http.StatusNotFound || hits.Load() != 0 {
		t.Fatalf("status %d hits %d, want 404 with no request reaching the private listener", rec.Code, hits.Load())
	}
}
