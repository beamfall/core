package genassets

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"
)

type assetKey struct {
	fingerprint string
	asset       string
}

type assetFlightCall struct {
	done chan struct{}
	err  error
	// abandoned marks a failure caused by the leader's own cancellation, which
	// waiters must not inherit (and so never cache as an asset failure).
	abandoned bool
}

// assetFlight deduplicates concurrent asset generations for the same
// (fingerprint, asset) pair.
type assetFlight struct {
	mu       sync.Mutex
	inflight map[assetKey]*assetFlightCall
}

func (f *assetFlight) Do(ctx context.Context, fingerprint, asset string, fn func() error) error {
	if fingerprint == "" {
		return fn()
	}
	key := assetKey{fingerprint: fingerprint, asset: asset}
retry:
	f.mu.Lock()
	if f.inflight == nil {
		f.inflight = make(map[assetKey]*assetFlightCall)
	}
	if c, ok := f.inflight[key]; ok {
		f.mu.Unlock()
		select {
		case <-c.done:
			if c.abandoned && ctx.Err() == nil {
				goto retry
			}
			return c.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	c := &assetFlightCall{done: make(chan struct{})}
	f.inflight[key] = c
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		delete(f.inflight, key)
		f.mu.Unlock()
		close(c.done)
	}()
	c.err = fn()
	c.abandoned = c.err != nil && ctx.Err() != nil
	return c.err
}

// errRecentlyFailed reports a source skipped because the same generation failed
// on it within failureCacheTTL.
var errRecentlyFailed = errors.New("generation recently failed for this source")

// failureCacheKey marks a context whose generations use the failure cache.
// Sweeps set it; a direct Generate call always tries.
type failureCacheKey struct{}

// generateFrom runs one asset's generation for the source it was given, once
// per source at a time. Under a sweep it skips a source that recently failed
// and records a new failure. Callers pass the source they selected: a Media can
// fall back to another Version, and that failure says nothing about its primary.
func (s *Service) generateFrom(ctx context.Context, fingerprint, asset string, fn func() error) error {
	cached := ctx.Value(failureCacheKey{}) != nil
	if cached && s.failures.failed(fingerprint, asset, time.Now()) {
		return errRecentlyFailed
	}
	err := s.flight.Do(ctx, fingerprint, asset, fn)
	if cached && err != nil && ctx.Err() == nil && !errors.Is(err, ErrLibrarySealed) {
		s.failures.record(fingerprint, asset, time.Now())
	}
	return err
}

const (
	maxFailureCacheEntries = 4096
	failureCacheTTL        = 15 * time.Minute
)

type failureEntry struct {
	key     assetKey
	expires time.Time
}

// failureCache is a bounded LRU negative-failure cache keyed by (fingerprint, asset)
// so sweeps and on-demand requests do not repeatedly respawn FFmpeg on a known
// undecodable file.
type failureCache struct {
	mu      sync.Mutex
	entries map[assetKey]*list.Element
	order   *list.List
}

func (c *failureCache) failed(fingerprint, asset string, now time.Time) bool {
	if fingerprint == "" {
		return false
	}
	key := assetKey{fingerprint: fingerprint, asset: asset}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return false
	}
	entry := elem.Value.(*failureEntry)
	if !now.Before(entry.expires) {
		c.order.Remove(elem)
		delete(c.entries, key)
		return false
	}
	c.order.MoveToFront(elem)
	return true
}

func (c *failureCache) record(fingerprint, asset string, now time.Time) {
	if fingerprint == "" {
		return
	}
	key := assetKey{fingerprint: fingerprint, asset: asset}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[assetKey]*list.Element)
		c.order = list.New()
	}
	expires := now.Add(failureCacheTTL)
	if elem, ok := c.entries[key]; ok {
		elem.Value.(*failureEntry).expires = expires
		c.order.MoveToFront(elem)
		return
	}
	elem := c.order.PushFront(&failureEntry{key: key, expires: expires})
	c.entries[key] = elem
	for c.order.Len() > maxFailureCacheEntries {
		back := c.order.Back()
		if back == nil {
			break
		}
		evicted := c.order.Remove(back).(*failureEntry)
		delete(c.entries, evicted.key)
	}
}
