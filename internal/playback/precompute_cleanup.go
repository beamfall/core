package playback

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/store"
)

// Self-cleaning defaults for the precomputed rendition cache (CORE-4029).
const (
	// DefaultPrecomputeIdleAfter expires a rendition not published or served
	// for this long.
	DefaultPrecomputeIdleAfter = 30 * 24 * time.Hour
	// DefaultPrecomputeSourceMissingGrace keeps renditions of a source file
	// marked missing this long, so an offline share does not empty the cache.
	DefaultPrecomputeSourceMissingGrace = 7 * 24 * time.Hour
	// DefaultPrecomputeInUseGrace protects a rendition served this recently
	// from every self-clean reason.
	DefaultPrecomputeInUseGrace = time.Hour
	// DefaultPrecomputeStagingMaxAge removes a staging directory untouched
	// this long: a generation writes segments into it continuously, so one
	// this stale belongs to a run that died without the startup sweep.
	DefaultPrecomputeStagingMaxAge = 24 * time.Hour
	// DefaultPrecomputeWatchedDelay is how long after a Media turns watched
	// its renditions are dropped, so the finishing play (credits included)
	// winds down first.
	DefaultPrecomputeWatchedDelay = 10 * time.Minute
	// DefaultPrecomputeWatchedInUseGrace keeps a watched Media's rendition
	// served this recently for the hourly pass: another Profile may have just
	// started it without a progress row yet.
	DefaultPrecomputeWatchedInUseGrace = 5 * time.Minute
)

// precomputeCleanupMu serialises cleanup passes in this process (startup,
// hourly, an operator's request, watched drops), so two passes never both
// evict against the same stale byte total.
var precomputeCleanupMu sync.Mutex

// PrecomputeCleanupPolicy bounds one self-cleaning pass. Zero durations take
// the defaults above; a negative IdleAfter disables idle expiry.
type PrecomputeCleanupPolicy struct {
	MaxBytes           int64
	IdleAfter          time.Duration
	SourceMissingGrace time.Duration
	InUseGrace         time.Duration
	StagingMaxAge      time.Duration
}

func (p PrecomputeCleanupPolicy) withDefaults() PrecomputeCleanupPolicy {
	switch {
	case p.IdleAfter == 0:
		p.IdleAfter = DefaultPrecomputeIdleAfter
	case p.IdleAfter < 0:
		p.IdleAfter = 0
	}
	if p.SourceMissingGrace <= 0 {
		p.SourceMissingGrace = DefaultPrecomputeSourceMissingGrace
	}
	if p.InUseGrace <= 0 {
		p.InUseGrace = DefaultPrecomputeInUseGrace
	}
	if p.StagingMaxAge <= 0 {
		p.StagingMaxAge = DefaultPrecomputeStagingMaxAge
	}
	return p
}

// PrecomputeCleanupResult reports one self-cleaning pass.
type PrecomputeCleanupResult struct {
	At             time.Time
	BytesFreed     int64
	StagingRemoved int
	// UntrackedRemoved counts published directories no catalog row
	// references, such as those of purged Media (CORE-4033).
	UntrackedRemoved int
	Evicted          map[store.PlaybackRenditionEvictReason]int
}

// CleanPrecomputeCache is the periodic self-cleaning pass of the rendition
// cache: it evicts orphaned, superseded, idle and (by value) over-budget
// renditions in the catalog first, then removes their bytes, and removes
// staging directories abandoned by a run that died. A crash between the two
// steps leaves only unreferenced directories, which the next pass removes
// once they are older than the in-use grace.
func CleanPrecomputeCache(ctx context.Context, st *store.Store, cacheRoot string, policy PrecomputeCleanupPolicy, now time.Time) (PrecomputeCleanupResult, error) {
	if st == nil {
		return PrecomputeCleanupResult{}, errors.New("store is required")
	}
	if strings.TrimSpace(cacheRoot) == "" {
		return PrecomputeCleanupResult{}, errors.New("cache root is required")
	}
	policy = policy.withDefaults()
	now = now.UTC()
	precomputeCleanupMu.Lock()
	defer precomputeCleanupMu.Unlock()
	result := PrecomputeCleanupResult{At: now, Evicted: map[store.PlaybackRenditionEvictReason]int{}}
	evicted, cleanupErr := st.CleanPlaybackRenditionCache(ctx, store.PlaybackRenditionCleanupPolicy{
		MaxBytes:           policy.MaxBytes,
		IdleAfter:          policy.IdleAfter,
		SourceMissingGrace: policy.SourceMissingGrace,
		InUseGrace:         policy.InUseGrace,
		Now:                now,
	})
	renditions := make([]store.PlaybackRendition, 0, len(evicted))
	for _, e := range evicted {
		result.Evicted[e.Reason]++
		renditions = append(renditions, e.PlaybackRendition)
	}
	freed, err := removeEvictedRenditions(cacheRoot, renditions)
	result.BytesFreed = freed
	cleanupErr = errors.Join(cleanupErr, err)
	removed, err := removeStaleStaging(cacheRoot, now.Add(-policy.StagingMaxAge))
	result.StagingRemoved = removed
	cleanupErr = errors.Join(cleanupErr, err)
	untracked, err := removeUntrackedPublished(ctx, st, cacheRoot, now.Add(-policy.InUseGrace))
	result.UntrackedRemoved = untracked
	return result, errors.Join(cleanupErr, err)
}

// removeUntrackedPublished removes published rendition directories no ready
// row references (CORE-4033). Purging Media cascades its rendition rows away,
// so no eviction ever names their bytes. It skips the pass while an Encrypted
// Library is sealed, and keeps anything modified after cutoff, so a
// generation renamed into place but not yet marked ready is never removed.
func removeUntrackedPublished(ctx context.Context, st *store.Store, cacheRoot string, cutoff time.Time) (int, error) {
	publishedRoot := filepath.Join(cacheRoot, ".precompute-published")
	info, err := os.Lstat(publishedRoot)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, fmt.Errorf("playback rendition published root %s is not a directory", publishedRoot)
	}
	paths, complete, err := st.ReadyPlaybackRenditionPathsComplete(ctx)
	if err != nil || !complete {
		return 0, err
	}
	referenced := make(map[string]bool, len(paths))
	for _, path := range paths {
		referenced[filepath.Clean(path)] = true
	}
	root, err := os.OpenRoot(publishedRoot)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	mediaDirs, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, err
	}
	removed := 0
	var cleanupErr error
	for _, mediaDir := range mediaDirs {
		if !mediaDir.IsDir() {
			continue
		}
		generations, err := fs.ReadDir(root.FS(), mediaDir.Name())
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		for _, generation := range generations {
			relative := filepath.Join(mediaDir.Name(), generation.Name())
			if referenced[filepath.Join(publishedRoot, relative)] {
				continue
			}
			stale, err := modifiedBefore(root.FS(), filepath.ToSlash(relative), cutoff)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
				continue
			}
			if !stale {
				continue
			}
			if err := removeRootedEntry(root, relative); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
				continue
			}
			removed++
		}
		if remaining, err := fs.ReadDir(root.FS(), mediaDir.Name()); err == nil && len(remaining) == 0 {
			_ = root.Remove(mediaDir.Name())
		}
	}
	return removed, cleanupErr
}

// DropWatchedPrecomputedRenditions drops the renditions of one Media once it
// is watched and no Profile has it in progress or next up (CORE-4029), and
// removes their bytes. It is idempotent.
func DropWatchedPrecomputedRenditions(ctx context.Context, st *store.Store, cacheRoot string, mediaID store.MediaID, now time.Time) (PrecomputeCleanupResult, error) {
	if st == nil {
		return PrecomputeCleanupResult{}, errors.New("store is required")
	}
	if strings.TrimSpace(cacheRoot) == "" {
		return PrecomputeCleanupResult{}, errors.New("cache root is required")
	}
	now = now.UTC()
	precomputeCleanupMu.Lock()
	defer precomputeCleanupMu.Unlock()
	result := PrecomputeCleanupResult{At: now, Evicted: map[store.PlaybackRenditionEvictReason]int{}}
	evicted, cleanupErr := st.EvictWatchedPlaybackRenditions(ctx, mediaID, DefaultPrecomputeWatchedInUseGrace, now)
	renditions := make([]store.PlaybackRendition, 0, len(evicted))
	for _, e := range evicted {
		result.Evicted[e.Reason]++
		renditions = append(renditions, e.PlaybackRendition)
	}
	freed, err := removeEvictedRenditions(cacheRoot, renditions)
	result.BytesFreed = freed
	return result, errors.Join(cleanupErr, err)
}

// removeEvictedRenditions removes the bytes of renditions their plane already
// marked evicted, through an os.Root so a catalog path cannot escape the
// cache. It returns the catalog size of the renditions it removed.
func removeEvictedRenditions(cacheRoot string, evicted []store.PlaybackRendition) (int64, error) {
	if len(evicted) == 0 {
		return 0, nil
	}
	var freed int64
	var cleanupErr error
	root, openErr := os.OpenRoot(cacheRoot)
	if openErr == nil {
		defer root.Close()
	} else if !errors.Is(openErr, os.ErrNotExist) {
		cleanupErr = openErr
	}
	for _, rendition := range evicted {
		if err := validateKnownRungID(rendition.RungID, rendition.Height); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		relative, ok := precomputeCacheRelativePath(cacheRoot, rendition.Path)
		if !ok {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("playback rendition %s path outside cache root", rendition.ID))
			continue
		}
		if root == nil {
			continue
		}
		if err := removeRootedEntry(root, relative); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		freed += rendition.SizeBytes
	}
	return freed, cleanupErr
}

// removeStaleStaging removes staging entries in which nothing was modified
// since cutoff. A staging directory that is a symlink is refused, so the
// pass can never walk into a directory outside the cache.
func removeStaleStaging(cacheRoot string, cutoff time.Time) (int, error) {
	stagingRoot := filepath.Join(cacheRoot, ".precompute-staging")
	info, err := os.Lstat(stagingRoot)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, fmt.Errorf("playback rendition staging %s is not a directory", stagingRoot)
	}
	root, err := os.OpenRoot(stagingRoot)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return 0, err
	}
	removed := 0
	var cleanupErr error
	for _, entry := range entries {
		// A live generation writes segments into a rung subdirectory,
		// which does not touch the staging entry's own mtime.
		stale, err := modifiedBefore(root.FS(), entry.Name(), cutoff)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		if !stale {
			continue
		}
		if err := removeRootedEntry(root, entry.Name()); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		removed++
	}
	return removed, cleanupErr
}

// modifiedBefore reports whether name and everything under it was last
// modified before cutoff. It does not follow symlinks.
func modifiedBefore(fsys fs.FS, name string, cutoff time.Time) (bool, error) {
	stale := true
	err := fs.WalkDir(fsys, name, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.ModTime().Before(cutoff) {
			stale = false
			return fs.SkipAll
		}
		return nil
	})
	return stale, err
}

// PrecomputeCacheStats counts how often playback found a precomputed
// rendition and keeps the last self-cleaning result, for the Console and
// agent reads (CORE-4029). In memory only: it restarts at zero with the
// server. A nil *PrecomputeCacheStats records nothing.
type PrecomputeCacheStats struct {
	hits   atomic.Int64
	misses atomic.Int64

	mu         sync.Mutex
	last       PrecomputeCleanupResult
	totalFreed int64
	sweeps     int64
	watched    int64
}

// PrecomputeCacheSnapshot is a copy of the counters.
type PrecomputeCacheSnapshot struct {
	Hits, Misses    int64
	Sweeps          int64
	TotalBytesFreed int64
	// WatchedDropped counts renditions dropped because their Media was
	// watched; their bytes are in TotalBytesFreed.
	WatchedDropped int64
	LastSweep      PrecomputeCleanupResult
}

func NewPrecomputeCacheStats() *PrecomputeCacheStats { return &PrecomputeCacheStats{} }

// RecordLookup counts one playback decision that wanted a transcoded stream:
// hit when a ready precomputed rendition served it.
func (s *PrecomputeCacheStats) RecordLookup(hit bool) {
	if s == nil {
		return
	}
	if hit {
		s.hits.Add(1)
	} else {
		s.misses.Add(1)
	}
}

// RecordCleanup keeps the result of a self-cleaning pass.
func (s *PrecomputeCacheStats) RecordCleanup(result PrecomputeCleanupResult) {
	if s == nil {
		return
	}
	copied := result
	copied.Evicted = make(map[store.PlaybackRenditionEvictReason]int, len(result.Evicted))
	for k, v := range result.Evicted {
		copied.Evicted[k] = v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last = copied
	s.totalFreed += result.BytesFreed
	s.sweeps++
}

// RecordWatchedDrop adds a watched-Media drop to the totals without
// replacing the last sweep.
func (s *PrecomputeCacheStats) RecordWatchedDrop(result PrecomputeCleanupResult) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.totalFreed += result.BytesFreed
	for _, n := range result.Evicted {
		s.watched += int64(n)
	}
}

func (s *PrecomputeCacheStats) Snapshot() PrecomputeCacheSnapshot {
	if s == nil {
		return PrecomputeCacheSnapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	last := s.last
	last.Evicted = make(map[store.PlaybackRenditionEvictReason]int, len(s.last.Evicted))
	for k, v := range s.last.Evicted {
		last.Evicted[k] = v
	}
	return PrecomputeCacheSnapshot{
		Hits:            s.hits.Load(),
		Misses:          s.misses.Load(),
		Sweeps:          s.sweeps,
		TotalBytesFreed: s.totalFreed,
		WatchedDropped:  s.watched,
		LastSweep:       last,
	}
}

// SetPrecomputeCacheStats names the counters playback decisions record
// precomputed-rendition hits and misses in. Nil (the default) records nothing.
func (s *Service) SetPrecomputeCacheStats(stats *PrecomputeCacheStats) {
	s.cacheStats = stats
}
