package mediahttp

import (
	"bytes"
	"container/list"
	"net/http"
	"path/filepath"
	"sync"
	"time"
)

const (
	defaultArtworkCacheMaxBytes int64 = 32 << 20
	maxArtworkCacheEntryBytes   int64 = 2 << 20
)

type artworkCacheKey struct {
	kind    string
	id      string
	slot    string
	bucket  string
	version string
}

type artworkCacheEntry struct {
	key         artworkCacheKey
	data        []byte
	name        string
	contentType string
	modTime     time.Time
}

func (e artworkCacheEntry) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", e.contentType)
	modTime := e.modTime
	if _, _, _, bound := CompatBindingFromContext(r.Context()); bound {
		modTime = time.Unix(0, 0)
	}
	http.ServeContent(w, r, e.name, modTime, bytes.NewReader(e.data))
}

func artworkContentType(path string) string {
	if filepath.Ext(path) == ".png" {
		return "image/png"
	}
	return "image/jpeg"
}

// artworkCache is a bounded, concurrency-safe in-memory LRU cache for
// non-encrypted artwork derivatives.
type artworkCache struct {
	mu       sync.Mutex
	maxBytes int64
	used     int64
	order    *list.List
	entries  map[artworkCacheKey]*list.Element
}

func newArtworkCache(maxBytes int64) *artworkCache {
	if maxBytes <= 0 {
		return nil
	}
	return &artworkCache{
		maxBytes: maxBytes,
		order:    list.New(),
		entries:  make(map[artworkCacheKey]*list.Element),
	}
}

func (c *artworkCache) get(key artworkCacheKey) (artworkCacheEntry, bool) {
	if c == nil || key.id == "" || key.version == "" {
		return artworkCacheEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return artworkCacheEntry{}, false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(artworkCacheEntry), true
}

func (c *artworkCache) put(entry artworkCacheEntry) {
	if c == nil || entry.key.id == "" || entry.key.version == "" || len(entry.data) == 0 {
		return
	}
	size := int64(len(entry.data))
	if size > maxArtworkCacheEntryBytes || size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.entries[entry.key]; ok {
		prev := elem.Value.(artworkCacheEntry)
		c.used -= int64(len(prev.data))
		elem.Value = entry
		c.used += size
		c.order.MoveToFront(elem)
	} else {
		elem := c.order.PushFront(entry)
		c.entries[entry.key] = elem
		c.used += size
	}
	c.evictOverBudget()
}

func (c *artworkCache) evictOverBudget() {
	for c.used > c.maxBytes {
		back := c.order.Back()
		if back == nil {
			return
		}
		evicted := c.order.Remove(back).(artworkCacheEntry)
		delete(c.entries, evicted.key)
		c.used -= int64(len(evicted.data))
	}
}

func (c *artworkCache) stats() (int, int64) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.used
}
