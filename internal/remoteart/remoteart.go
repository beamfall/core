// Package remoteart serves third-party artwork through the server (CORE-2966).
// Directory results name images on hosts the client has no relationship with;
// loading them directly would hand each directory the client's address. The
// graph registers each image address it returns and hands the client an
// opaque server-relative path instead. Only registered addresses are fetched,
// so the route is not an open proxy, and every fetch goes through the shared
// egress-guarded fetcher (https only, hostnames only, private and loopback
// addresses refused at dial, credentials refused in the address) under a size
// cap, a type check and a request budget.
package remoteart

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// RoutePrefix is the path the registered images are served under.
	RoutePrefix = "/api/remote-artwork/"
	// MaxImageBytes caps one fetched image.
	MaxImageBytes = 4 << 20

	keyLength       = 32
	maxSources      = 4096
	cacheBytes      = 64 << 20
	cacheTTL        = 24 * time.Hour
	failureTTL      = 5 * time.Minute
	fetchTimeout    = 20 * time.Second
	fetchesPerMin   = 120
	clientCacheSecs = 86400
)

// Fetcher is the egress-guarded document fetcher (scrape.Engine).
type Fetcher interface {
	CheckDocumentURL(*url.URL) error
	FetchDocumentLimited(ctx context.Context, rawURL string, headers map[string]string, maxBytes int64, admit func() error) ([]byte, *url.URL, error)
}

var (
	errThrottled   = errors.New("remote artwork fetch budget exhausted")
	errNotAnImage  = errors.New("remote artwork is not an allowed image type")
	allowedImageCT = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true}
)

type image struct {
	data        []byte
	contentType string
	err         error
	expires     time.Time
}

type call struct {
	done  chan struct{}
	image image
}

// Proxy registers remote image addresses and serves them by key.
type Proxy struct {
	fetcher Fetcher
	now     func() time.Time

	mu          sync.Mutex
	sources     map[string]string
	sourceOrder []string
	cache       map[string]image
	cacheOrder  []string
	cacheSize   int
	inFlight    map[string]*call
	fetches     []time.Time
}

// New returns a Proxy fetching through fetcher.
func New(fetcher Fetcher, now func() time.Time) *Proxy {
	if now == nil {
		now = time.Now
	}
	return &Proxy{
		fetcher:  fetcher,
		now:      now,
		sources:  map[string]string{},
		cache:    map[string]image{},
		inFlight: map[string]*call{},
	}
}

// Allowed reports whether Register would accept rawURL: an https address the
// egress guard admits. It registers nothing, so a writer can drop an address
// the proxy would never serve before it is stored.
func (p *Proxy) Allowed(rawURL string) bool {
	_, ok := p.source(rawURL)
	return ok
}

// source returns the canonical fetch address for rawURL, or false when the
// address is empty or the egress guard refuses it before any request.
func (p *Proxy) source(rawURL string) (string, bool) {
	rawURL = strings.TrimSpace(rawURL)
	if p == nil || rawURL == "" {
		return "", false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || p.fetcher.CheckDocumentURL(parsed) != nil {
		return "", false
	}
	parsed.Fragment = ""
	return parsed.String(), true
}

// Register returns the server-relative path serving rawURL, or "" when the
// address is empty or the egress guard refuses it before any request.
func (p *Proxy) Register(rawURL string) string {
	source, ok := p.source(rawURL)
	if !ok {
		return ""
	}
	sum := sha256.Sum256([]byte(source))
	key := hex.EncodeToString(sum[:])[:keyLength]
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.sources[key]; !ok {
		p.sources[key] = source
		p.sourceOrder = append(p.sourceOrder, key)
		for len(p.sourceOrder) > maxSources {
			delete(p.sources, p.sourceOrder[0])
			p.sourceOrder = p.sourceOrder[1:]
		}
	}
	return RoutePrefix + key
}

// Serve writes the image registered under key. The caller has authenticated
// the request. An unknown key and a refused or failed fetch answer the same
// 404, so the route reveals nothing about the upstream.
func (p *Proxy) Serve(w http.ResponseWriter, r *http.Request, key string) {
	if !validKey(key) {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	img, ok := p.image(r.Context(), key)
	if !ok {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	if errors.Is(img.err, errThrottled) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "artwork temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	if img.err != nil {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", img.contentType)
	h.Set("Content-Length", strconv.Itoa(len(img.data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, max-age="+strconv.Itoa(clientCacheSecs))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(img.data)
}

func validKey(key string) bool {
	if len(key) != keyLength {
		return false
	}
	for _, c := range key {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// image returns the cached image for key, joining an in-flight fetch or
// starting one. ok is false for a key that was never registered.
func (p *Proxy) image(ctx context.Context, key string) (image, bool) {
	p.mu.Lock()
	if cached, hit := p.cache[key]; hit && p.now().Before(cached.expires) {
		p.mu.Unlock()
		return cached, true
	}
	source, known := p.sources[key]
	if !known {
		p.mu.Unlock()
		return image{}, false
	}
	c, joining := p.inFlight[key]
	if !joining {
		c = &call{done: make(chan struct{})}
		p.inFlight[key] = c
	}
	p.mu.Unlock()
	if !joining {
		// The fetch outlives a caller that gives up, so a waiter still gets it.
		go p.fetch(context.WithoutCancel(ctx), key, source, c)
	}
	select {
	case <-c.done:
		return c.image, true
	case <-ctx.Done():
		return image{err: ctx.Err()}, true
	}
}

func (p *Proxy) fetch(ctx context.Context, key, source string, c *call) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	// The fetcher may not keep the admission error's identity, so note it here.
	throttled := false
	admit := func() error {
		err := p.admit()
		throttled = throttled || err != nil
		return err
	}
	data, _, err := p.fetcher.FetchDocumentLimited(ctx, source, map[string]string{"Accept": "image/*"}, MaxImageBytes, admit)
	img := image{data: data}
	switch {
	case throttled:
		img = image{err: errThrottled}
	case err == nil:
		img.contentType = http.DetectContentType(data)
		if !allowedImageCT[img.contentType] {
			img = image{err: errNotAnImage}
		}
	default:
		img = image{err: err}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.inFlight, key)
	c.image = img
	close(c.done)
	if errors.Is(img.err, errThrottled) {
		return // budget refusals are not the image's fault: retry next time
	}
	ttl := cacheTTL
	if img.err != nil {
		ttl = failureTTL
	}
	img.expires = p.now().Add(ttl)
	p.storeLocked(key, img)
}

func (p *Proxy) storeLocked(key string, img image) {
	if old, ok := p.cache[key]; ok {
		p.cacheSize -= len(old.data)
	} else {
		p.cacheOrder = append(p.cacheOrder, key)
	}
	p.cache[key] = img
	p.cacheSize += len(img.data)
	for p.cacheSize > cacheBytes && len(p.cacheOrder) > 0 {
		oldest := p.cacheOrder[0]
		p.cacheOrder = p.cacheOrder[1:]
		p.cacheSize -= len(p.cache[oldest].data)
		delete(p.cache, oldest)
	}
}

// admit spends one request from the per-minute fetch budget; redirect hops
// each need admission too.
func (p *Proxy) admit() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	cutoff := p.now().Add(-time.Minute)
	kept := p.fetches[:0]
	for _, at := range p.fetches {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	p.fetches = kept
	if len(p.fetches) >= fetchesPerMin {
		return errThrottled
	}
	p.fetches = append(p.fetches, p.now())
	return nil
}
