package playback

import (
	"context"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

// copyPeakFacts is the read side of the measured-evidence store.
type copyPeakFacts interface {
	CopyPeakFactFor(ctx context.Context, fingerprint string, algorithm int) (store.CopyPeakFact, bool, error)
}

// copyPeakFactsFor selects the evidence source for a store. It is a seam for
// package tests that exercise audio-copy mechanics without a scan; production
// always reads the catalog.
var copyPeakFactsFor = func(st *store.Store) copyPeakFacts { return st }

// CopyPeakScanner asks for a background measurement of one file's copy-video
// peak (CORE-3878, #220). It must not block on the scan: playback has already
// chosen a bounded transcode for this request. Optional; nil never scans.
type CopyPeakScanner func(ctx context.Context, mediaID store.MediaID, fingerprint string)

// SetCopyPeakScanner wires the background scan trigger at composition.
func (s *Service) SetCopyPeakScanner(scan CopyPeakScanner) { s.copyPeakScanner = scan }

// withCopyPeakEvidence stamps measured evidence onto the grant. Every Part of
// the chosen Version must have a fact for the current content fingerprint and
// algorithm version; the grant carries the largest peak. Missing evidence
// (never scanned, content replaced, other algorithm) reports false after
// requesting a scan, so the caller transcodes or refuses and never copies
// under a guessed bandwidth. It reads only the catalog: no source file I/O.
func (s *Service) withCopyPeakEvidence(ctx context.Context, grant streamtoken.Grant, media store.Media, file store.MediaFile, parts []PartInfo) (streamtoken.Grant, bool) {
	files := make([]store.MediaFile, 0, max(1, len(parts)))
	for _, part := range parts {
		files = append(files, part.file)
	}
	if len(files) == 0 {
		files = append(files, file)
	}
	var peak int64
	complete := true
	for _, f := range files {
		if f.ContentFingerprint == "" {
			complete = false
			continue
		}
		fact, ok, err := copyPeakFactsFor(s.store).CopyPeakFactFor(ctx, f.ContentFingerprint, ffmpeg.CopyPeakAlgorithmVersion)
		if err != nil || !ok || fact.PeakBitsPerSecond <= 0 {
			complete = false
			if s.copyPeakScanner != nil {
				s.copyPeakScanner(ctx, media.ID, f.ContentFingerprint)
			}
			continue
		}
		peak = max(peak, fact.PeakBitsPerSecond)
	}
	if !complete || peak <= 0 {
		return grant, false
	}
	grant.HLSCopyPeakBPS = peak
	grant.HLSCopyPeakAlgorithm = ffmpeg.CopyPeakAlgorithmVersion
	return grant, true
}
