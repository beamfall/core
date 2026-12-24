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
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	stdimage "image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net"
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

	keyLength         = 32
	maxSources        = 4096
	cacheBytes        = 64 << 20
	cacheTTL          = 24 * time.Hour
	failureTTL        = 5 * time.Minute
	fetchTimeout      = 20 * time.Second
	fetchesPerMin     = 120
	userFetchesPerMin = 30
	maxImageDimension = 16384
	clientCacheSecs   = 86400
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

type sourceEntry struct {
	key    string
	source string
}

type cacheEntry struct {
	key string
	img image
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
	sources     map[string]*list.Element
	sourceOrder *list.List
	cache       map[string]*list.Element
	cacheOrder  *list.List
	cacheSize   int
	inFlight    map[string]*call
	fetches     []time.Time
	userFetches map[string][]time.Time
}

// New returns a Proxy fetching through fetcher.
func New(fetcher Fetcher, now func() time.Time) *Proxy {
	if now == nil {
		now = time.Now
	}
	return &Proxy{
		fetcher:     fetcher,
		now:         now,
		sources:     map[string]*list.Element{},
		sourceOrder: list.New(),
		cache:       map[string]*list.Element{},
		cacheOrder:  list.New(),
		inFlight:    map[string]*call{},
		userFetches: map[string][]time.Time{},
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
	if elem, ok := p.sources[key]; ok {
		p.sourceOrder.MoveToFront(elem)
	} else {
		p.sources[key] = p.sourceOrder.PushFront(&sourceEntry{key: key, source: source})
		for p.sourceOrder.Len() > maxSources {
			back := p.sourceOrder.Back()
			if back == nil {
				break
			}
			evicted := p.sourceOrder.Remove(back).(*sourceEntry)
			delete(p.sources, evicted.key)
		}
	}
	return RoutePrefix + key
}

// Serve writes the image registered under key. The caller has authenticated
// the request and names its user, whose fetch budget a miss spends (the
// client's remote host when empty). An unknown key and a refused or failed fetch answer the same
// 404, so the route reveals nothing about the upstream.
func (p *Proxy) Serve(w http.ResponseWriter, r *http.Request, key, user string) {
	if !validKey(key) {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	if user == "" {
		user = remoteHost(r)
	}
	img, ok := p.image(r.Context(), key, user)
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

func remoteHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// image returns the cached image for key, joining an in-flight fetch or
// starting one. ok is false for a key that was never registered.
func (p *Proxy) image(ctx context.Context, key, user string) (image, bool) {
	p.mu.Lock()
	if elem, hit := p.cache[key]; hit {
		entry := elem.Value.(*cacheEntry)
		if p.now().Before(entry.img.expires) {
			p.cacheOrder.MoveToFront(elem)
			p.mu.Unlock()
			return entry.img, true
		}
	}
	elem, known := p.sources[key]
	if !known {
		p.mu.Unlock()
		return image{}, false
	}
	p.sourceOrder.MoveToFront(elem)
	source := elem.Value.(*sourceEntry).source
	c, joining := p.inFlight[key]
	if !joining {
		c = &call{done: make(chan struct{})}
		p.inFlight[key] = c
	}
	p.mu.Unlock()
	if !joining {
		// The fetch outlives a caller that gives up, so a waiter still gets it.
		go p.fetch(context.WithoutCancel(ctx), key, source, user, c)
	}
	select {
	case <-c.done:
		return c.image, true
	case <-ctx.Done():
		return image{err: ctx.Err()}, true
	}
}

func (p *Proxy) fetch(ctx context.Context, key, source, user string, c *call) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	// The fetcher may not keep the admission error's identity, so note it here.
	throttled := false
	admit := func() error {
		err := p.admit(user)
		throttled = throttled || err != nil
		return err
	}
	data, _, err := p.fetcher.FetchDocumentLimited(ctx, source, map[string]string{"Accept": "image/*"}, MaxImageBytes, admit)
	img := image{data: data}
	switch {
	case throttled:
		img = image{err: errThrottled}
	case err == nil:
		ct, ok := validateImageBytes(data)
		if !ok {
			img = image{err: errNotAnImage}
		} else {
			img.contentType = ct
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

func validateImageBytes(data []byte) (string, bool) {
	ct := http.DetectContentType(data)
	if !allowedImageCT[ct] {
		return "", false
	}
	var width, height int
	if ct == "image/webp" {
		width, height = webpSize(data)
	} else {
		cfg, format, err := stdimage.DecodeConfig(bytes.NewReader(data))
		if err != nil || "image/"+format != ct {
			return "", false
		}
		width, height = cfg.Width, cfg.Height
	}
	if width <= 0 || height <= 0 || width > maxImageDimension || height > maxImageDimension {
		return "", false
	}
	return ct, true
}

// webpSize reads the canvas size from the first chunk of a WebP, or zeros when
// the header is truncated or inconsistent. The standard library has no WebP
// decoder.
func webpSize(data []byte) (int, int) {
	if len(data) < 25 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" ||
		int64(binary.LittleEndian.Uint32(data[4:8]))+8 > int64(len(data)) ||
		int64(binary.LittleEndian.Uint32(data[16:20]))+20 > int64(len(data)) {
		return 0, 0
	}
	chunk := data[20:]
	switch string(data[12:16]) {
	case "VP8 ":
		if len(chunk) >= 10 && bytes.Equal(chunk[3:6], []byte{0x9d, 0x01, 0x2a}) {
			return int(binary.LittleEndian.Uint16(chunk[6:8]) & 0x3fff), int(binary.LittleEndian.Uint16(chunk[8:10]) & 0x3fff)
		}
	case "VP8L":
		if len(chunk) >= 5 && chunk[0] == 0x2f {
			bits := binary.LittleEndian.Uint32(chunk[1:5])
			return int(bits&0x3fff) + 1, int(bits>>14&0x3fff) + 1
		}
	case "VP8X":
		if len(chunk) >= 10 {
			uint24 := func(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }
			return uint24(chunk[4:7]) + 1, uint24(chunk[7:10]) + 1
		}
	}
	return 0, 0
}

func (p *Proxy) storeLocked(key string, img image) {
	if elem, ok := p.cache[key]; ok {
		entry := elem.Value.(*cacheEntry)
		p.cacheSize -= len(entry.img.data)
		entry.img = img
		p.cacheOrder.MoveToFront(elem)
	} else {
		p.cache[key] = p.cacheOrder.PushFront(&cacheEntry{key: key, img: img})
	}
	p.cacheSize += len(img.data)
	for p.cacheSize > cacheBytes && p.cacheOrder.Len() > 0 {
		back := p.cacheOrder.Back()
		if back == nil {
			break
		}
		evicted := p.cacheOrder.Remove(back).(*cacheEntry)
		p.cacheSize -= len(evicted.img.data)
		delete(p.cache, evicted.key)
	}
}

// admit spends one request from the global and per-user per-minute fetch
// budgets; redirect hops each need admission too.
func (p *Proxy) admit(user string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	cutoff := now.Add(-time.Minute)
	p.fetches = pruneTimes(p.fetches, cutoff)
	if len(p.fetches) >= fetchesPerMin {
		return errThrottled
	}
	if user != "" {
		if p.userFetches == nil {
			p.userFetches = map[string][]time.Time{}
		}
		// Sweep every user, or one who never returns stays forever. The global
		// budget above bounds the map to fetchesPerMin users.
		for id, times := range p.userFetches {
			if kept := pruneTimes(times, cutoff); len(kept) > 0 {
				p.userFetches[id] = kept
			} else {
				delete(p.userFetches, id)
			}
		}
		uf := p.userFetches[user]
		if len(uf) >= userFetchesPerMin {
			return errThrottled
		}
		p.userFetches[user] = append(uf, now)
	}
	p.fetches = append(p.fetches, now)
	return nil
}

func pruneTimes(times []time.Time, cutoff time.Time) []time.Time {
	kept := times[:0]
	for _, at := range times {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	return kept
}
