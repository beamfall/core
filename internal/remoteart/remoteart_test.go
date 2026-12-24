package remoteart

import (
	"bytes"
	"context"
	"errors"
	stdimage "image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
)

// validPNG is a minimal valid 1x1 PNG that passes both content sniffing and
// image.DecodeConfig.
var validPNG = func() []byte {
	var buf bytes.Buffer
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}()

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
	p.Serve(rec, httptest.NewRequest(http.MethodGet, path, nil), strings.TrimPrefix(path, RoutePrefix), "")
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
	fetcher := &stubFetcher{body: validPNG}
	p := New(fetcher, nil)
	path := p.Register("https://img.example.com/a.png")
	for range 2 {
		rec := serve(p, path)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Body.Len() != len(validPNG) {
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
		"truncated": {body: []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")},
		"oversized": {body: append(append([]byte{}, validPNG...), make([]byte, MaxImageBytes)...)},
		"upstream":  {err: errors.New("status 500")},
	}
	for name, fetcher := range cases {
		p := New(fetcher, nil)
		if rec := serve(p, p.Register("https://img.example.com/"+name)); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: status %d, want 404", name, rec.Code)
		}
	}
	p := New(&stubFetcher{body: validPNG}, nil)
	for _, path := range []string{RoutePrefix + strings.Repeat("0", keyLength), RoutePrefix + "../../etc", RoutePrefix} {
		if rec := serve(p, path); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: status %d, want 404", path, rec.Code)
		}
	}
}

func TestServeBudgetRefusalIsRetriedNotCached(t *testing.T) {
	fetcher := &stubFetcher{body: validPNG}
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

func TestServePerUserBudgetDoesNotStarveOtherUsers(t *testing.T) {
	fetcher := &stubFetcher{body: validPNG}
	now := time.Unix(1_800_000_000, 0)
	p := New(fetcher, func() time.Time { return now })
	serveAs := func(user, url string) *httptest.ResponseRecorder {
		path := p.Register(url)
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = user + ":1234"
		rec := httptest.NewRecorder()
		p.Serve(rec, req, strings.TrimPrefix(path, RoutePrefix), "")
		return rec
	}
	for i := range userFetchesPerMin {
		if rec := serveAs("10.0.0.1", "https://img.example.com/u1/"+strconv.Itoa(i)+".png"); rec.Code != http.StatusOK {
			t.Fatalf("user1 request %d status = %d, want 200", i, rec.Code)
		}
	}
	if rec := serveAs("10.0.0.1", "https://img.example.com/u1/over.png"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("user1 over-budget status = %d, want 503", rec.Code)
	}
	if rec := serveAs("10.0.0.2", "https://img.example.com/u2/ok.png"); rec.Code != http.StatusOK {
		t.Fatalf("user2 status = %d, want 200 (global budget still available)", rec.Code)
	}
}

func TestSourcesLRUEvictionPromotesAccessedEntries(t *testing.T) {
	p := New(&stubFetcher{body: validPNG}, nil)
	first := p.Register("https://img.example.com/0.png")
	firstKey := strings.TrimPrefix(first, RoutePrefix)
	for i := 1; i < maxSources; i++ {
		p.Register("https://img.example.com/" + strconv.Itoa(i) + ".png")
	}
	// Re-registering promotes firstKey to MRU, so key 1 becomes the LRU victim.
	p.Register("https://img.example.com/0.png")
	p.Register("https://img.example.com/new.png")
	if _, ok := p.sources[firstKey]; !ok {
		t.Fatal("MRU source was evicted instead of LRU source")
	}
	second := p.Register("https://img.example.com/1.png")
	_ = second
	if len(p.sources) != maxSources {
		t.Fatalf("sources len = %d, want %d", len(p.sources), maxSources)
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
		_, _ = w.Write(validPNG)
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

func TestServeAcceptsWebPAndRefusesTruncatedWebP(t *testing.T) {
	// 1x1 lossless WebP.
	webp := []byte("RIFF\x1a\x00\x00\x00WEBPVP8L\x0d\x00\x00\x00\x2f\x00\x00\x00\x10\x07\x10\x11\x11\x88\x88\xfe\x07\x00")
	for name, tc := range map[string]struct {
		body []byte
		want int
	}{
		"valid":     {webp, http.StatusOK},
		"truncated": {webp[:18], http.StatusNotFound},
	} {
		p := New(&stubFetcher{body: tc.body}, nil)
		if rec := serve(p, p.Register("https://img.example.com/a.webp")); rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d", name, rec.Code, tc.want)
		}
	}
}

func TestFetchBudgetFollowsUserNotRemoteHost(t *testing.T) {
	p := New(&stubFetcher{body: validPNG}, nil)
	get := func(user string, i int) int {
		path := p.Register("https://img.example.com/" + strconv.Itoa(i) + ".png")
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		p.Serve(rec, req, strings.TrimPrefix(path, RoutePrefix), user)
		return rec.Code
	}
	for i := range userFetchesPerMin {
		get("alice", i)
	}
	if code := get("alice", userFetchesPerMin); code != http.StatusServiceUnavailable {
		t.Fatalf("over budget user: status %d, want 503", code)
	}
	if code := get("bob", userFetchesPerMin+1); code != http.StatusOK {
		t.Fatalf("other user behind the same host: status %d, want 200", code)
	}
}

func TestFetchBudgetForgetsIdleUsers(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	p := New(&stubFetcher{body: validPNG}, func() time.Time { return now })
	for i := range fetchesPerMin {
		if err := p.admit("visitor-" + strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(time.Minute)
	if err := p.admit("alice"); err != nil {
		t.Fatal(err)
	}
	if len(p.userFetches) != 1 || len(p.userFetches["alice"]) != 1 {
		t.Fatalf("stored users = %d, want only alice", len(p.userFetches))
	}
}
