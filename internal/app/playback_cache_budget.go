package app

import (
	"context"
	"log/slog"
	"math"
	"os"
	"path/filepath"

	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/store"
)

// playbackCacheBudget computes the rendition cache's effective budget from the
// configured cap and the free space on the cache volume (CORE-4029), and
// publishes it to the admission governor so generation stops before the
// volume fills.
type playbackCacheBudget struct {
	store      *store.Store
	probeDir   string // the cache root; its nearest existing ancestor is probed
	configured int64
	explicit   bool
	governor   *playback.PrecomputeResourceGovernor
	freeBytes  func(string) (uint64, bool, error)
	logger     *slog.Logger
}

// Effective returns the budget for now and sets it on the governor. A failed
// probe keeps the configured cap.
func (b *playbackCacheBudget) Effective(ctx context.Context) int64 {
	if b == nil || b.configured <= 0 {
		return 0
	}
	var ready int64
	readyKnown := false
	if b.store != nil {
		if health, err := b.store.PlaybackRenditionCacheHealth(ctx); err == nil {
			ready, readyKnown = health.ReadyBytes, true
		} else if b.logger != nil {
			b.logger.WarnContext(ctx, "playback cache budget: reading ready bytes failed", "error", err)
		}
	}
	var free int64
	diskKnown := false
	if b.freeBytes != nil && readyKnown {
		raw, ok, err := b.freeBytes(existingAncestor(b.probeDir))
		switch {
		case err != nil:
			if b.logger != nil {
				b.logger.WarnContext(ctx, "playback cache budget: probing free disk failed", "error", err)
			}
		case ok:
			free, diskKnown = int64(min(raw, uint64(math.MaxInt64))), true //nolint:gosec // G115: clamped to MaxInt64.
		}
	}
	budget := playback.EffectivePrecomputeBudget(b.configured, b.explicit, free, ready, diskKnown)
	b.governor.SetBudget(budget)
	return budget
}

// existingAncestor returns dir, or its nearest ancestor that exists, so the
// probe measures the volume the cache is (or will be) on, even when the cache
// directory is a separate mount or not created yet.
func existingAncestor(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}
