package skipdetect

import (
	"container/list"
	"context"
	"os"
	"runtime/debug"
	"sync"
)

// A sweep compares each item with every sibling. Reuse only the fixed windows,
// not arbitrary confirmation spans, marker decisions or failed reads. A key
// identifies a file revision, without retaining paths or source audio.
type fileRevision struct {
	device, inode           uint64
	size, modified, changed int64
}

func revisionOf(path string) (fileRevision, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fileRevision{}, false
	}
	version := signatureIdentity(info)
	version.size = info.Size()
	version.modified = info.ModTime().UnixNano()
	return version, version.inode != 0 && version.changed != 0
}

type signatureKey struct {
	fileRevision
	windows  int
	tail     bool
	duration int
}

type signatureCache[T uint32 | float64] struct {
	mu                  sync.Mutex
	maxSamples, samples int
	items               map[signatureKey]*list.Element
	order               list.List
}

type signatureEntry[T uint32 | float64] struct {
	key    signatureKey
	values []T
}

// Split the payload budget between spectral frames and loudness so a few
// long files cannot evict every sibling's head and tail. Respect a smaller
// Go memory limit and allocate on demand only.
func (s *Service) initSweepCaches() {
	bytes := int(min(256<<20, debug.SetMemoryLimit(-1)/16))
	s.spectralCache = &signatureCache[uint32]{maxSamples: bytes / 2 / 4}
	s.loudnessCache = &signatureCache[float64]{maxSamples: bytes / 2 / 8}
}

func (c *signatureCache[T]) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.order.Init()
	c.items = nil
	c.samples = 0
}

// Cached slices are immutable inside the detector. Never hold the lock across
// filesystem operations or a decoder that may yield to playback.
func (c *signatureCache[T]) read(ctx context.Context, path string, key signatureKey, decode func() ([]T, error)) ([]T, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c == nil {
		return decode()
	}
	before, ok := revisionOf(path)
	if !ok {
		return decode()
	}
	key.fileRevision = before
	c.mu.Lock()
	if element := c.items[key]; element != nil {
		c.order.MoveToFront(element)
		values := element.Value.(signatureEntry[T]).values
		c.mu.Unlock()
		return values, ctx.Err()
	}
	c.mu.Unlock()

	values, err := decode()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(values) == 0 || len(values) > c.maxSamples {
		return values, err
	}
	if after, ok := revisionOf(path); !ok || before != after {
		return values, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.items[key] != nil {
		return values, nil
	}
	if c.items == nil {
		c.items = make(map[signatureKey]*list.Element)
	}
	// Also bound bookkeeping when inputs are very short.
	for c.samples+len(values) > c.maxSamples || len(c.items) >= 16384 {
		old := c.order.Remove(c.order.Back()).(signatureEntry[T])
		delete(c.items, old.key)
		c.samples -= len(old.values)
	}
	// A returned window may be a subslice of a much larger allocation.
	stored := make([]T, len(values))
	copy(stored, values)
	c.items[key] = c.order.PushFront(signatureEntry[T]{key, stored})
	c.samples += len(stored)
	return values, nil
}

func (s *Service) spectralHead(ctx context.Context, spectral spectralFingerprinter, path string, windows int) ([]uint32, error) {
	return s.spectralCache.read(ctx, path, signatureKey{windows: windows}, func() ([]uint32, error) {
		return spectral.SpectralFingerprint(ctx, path, windows)
	})
}

func (s *Service) loudness(ctx context.Context, path string, windows int) ([]float64, error) {
	return s.loudnessCache.read(ctx, path, signatureKey{windows: windows}, func() ([]float64, error) {
		return s.detector.AudioFingerprint(ctx, path, windows)
	})
}
