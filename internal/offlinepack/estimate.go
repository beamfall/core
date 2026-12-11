package offlinepack

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// Qualities lists the offered download qualities, best first.
var Qualities = []string{QualityOriginal, QualityHigh, QualityMedium, QualityLow}

// QualityKbps reports the total (video plus audio) bitrate ceiling, in kbps, of
// a reduced quality's transcode preset, and whether the quality has one. The
// composition root wires it from the FFmpeg pack presets the Transcoder uses.
type QualityKbps func(quality string) (int, bool)

// ErrNoQualityRate is returned by Estimate when a reduced quality has no
// configured preset bitrate.
var ErrNoQualityRate = errors.New("offline pack: no bitrate is configured for the quality")

// QualityEstimate is the estimated size of a pack at one quality. Kbps is the
// average rate over the pack's duration, zero when no item records one.
type QualityEstimate struct {
	Quality       string
	Bytes         uint64
	Kbps          int
	WillTranscode bool
}

// PackEstimate is the pre-download estimate for a target: the Media a build
// would pack, their total duration and the estimated size at each quality.
type PackEstimate struct {
	ItemCount       int
	DurationSeconds int
	Qualities       []QualityEstimate
}

// estimateItem is one packed Media: its class, summed source bytes across its
// selected Version's Parts, and catalog duration.
type estimateItem struct {
	class           store.MediaClass
	sourceBytes     uint64
	durationSeconds int
}

// willTranscode reports whether a build at quality transcodes an item of
// class: only video at a reduced quality does; audio keeps its bytes.
func willTranscode(class store.MediaClass, quality string) bool {
	return class == store.MediaClassVideo && quality != QualityOriginal
}

// Estimate sizes the pack a build of req's target would produce at each of
// Qualities, without building or writing anything. It resolves the target
// exactly as BuildPack does (same resolver, caller's Library filter, visible
// Media only), so the item set matches a build's. Original is the summed
// source bytes; a transcoded video item is its preset's bitrate ceiling over
// its duration, never more than its source; audio keeps its source bytes at
// every quality.
func (s *Service) Estimate(ctx context.Context, scope auth.Scope, req BuildPackRequest) (PackEstimate, error) {
	target, err := s.resolveTargetMedia(ctx, scope, req)
	if err != nil {
		return PackEstimate{}, err
	}
	items := make([]estimateItem, 0, len(target.ids))
	for _, id := range target.ids {
		media, ok := target.visible[id]
		if !ok {
			continue
		}
		item, err := s.estimateItem(ctx, scope, media, target.filter, req.SelectedVersions[id])
		if err != nil {
			return PackEstimate{}, err
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		return PackEstimate{}, ErrEmptyTarget
	}
	return s.estimateQualities(items)
}

func (s *Service) estimateItem(ctx context.Context, scope auth.Scope, media store.Media, filter store.LibraryFilter, version string) (estimateItem, error) {
	if media.Class != store.MediaClassAudio && media.Class != store.MediaClassVideo {
		return estimateItem{}, errors.New("offline pack supports audio and video Media only")
	}
	encrypted := s.isEncrypted(media.LibraryID)
	if err := s.reauthorizeBuildSources(ctx, scope, packBuildSource{mediaID: media.ID, libraryID: media.LibraryID, encrypted: encrypted}); err != nil {
		return estimateItem{}, err
	}
	parts, err := s.selectedVersionParts(ctx, media.ID, filter, version)
	if err != nil {
		return estimateItem{}, err
	}
	item := estimateItem{class: media.Class, durationSeconds: max(media.DurationSeconds, 0)}
	for _, file := range parts {
		size, err := s.catalogPlaintextSize(ctx, media.LibraryID, file, encrypted)
		if err != nil {
			return estimateItem{}, err
		}
		item.sourceBytes += size
	}
	return item, nil
}

func (s *Service) estimateQualities(items []estimateItem) (PackEstimate, error) {
	out := PackEstimate{ItemCount: len(items), Qualities: make([]QualityEstimate, 0, len(Qualities))}
	for _, item := range items {
		out.DurationSeconds += item.durationSeconds
	}
	for _, quality := range Qualities {
		estimate := QualityEstimate{Quality: quality}
		for _, item := range items {
			bytes := item.sourceBytes
			if willTranscode(item.class, quality) {
				estimate.WillTranscode = true
				kbps, ok := 0, false
				if s.qualityKbps != nil {
					kbps, ok = s.qualityKbps(quality)
				}
				if !ok || kbps <= 0 {
					return PackEstimate{}, fmt.Errorf("%w: %q", ErrNoQualityRate, quality)
				}
				if item.durationSeconds > 0 {
					if ceiling := uint64(kbps) * 125 * uint64(item.durationSeconds); ceiling < bytes {
						bytes = ceiling
					}
				}
			}
			estimate.Bytes += bytes
		}
		if out.DurationSeconds > 0 {
			millis := 1000 * uint64(out.DurationSeconds)
			if kbps := (estimate.Bytes*8 + millis/2) / millis; kbps <= math.MaxInt32 {
				estimate.Kbps = int(kbps)
			}
		}
		out.Qualities = append(out.Qualities, estimate)
	}
	return out, nil
}
