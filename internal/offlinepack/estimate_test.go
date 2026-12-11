package offlinepack

import (
	"context"
	"errors"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// setEstimateFixture re-imports a fixture Media's file as class with a
// recorded catalog size and duration.
func setEstimateFixture(t *testing.T, st *store.Store, id store.MediaID, class store.MediaClass, sizeBytes int64, durationSeconds int) {
	t.Helper()
	ctx := context.Background()
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	rows, err := st.VisibleMediaBatch(ctx, []store.MediaID{id}, filter)
	if err != nil {
		t.Fatal(err)
	}
	files, err := st.MediaFilesForMedia(ctx, id, filter)
	if err != nil || len(files) == 0 {
		t.Fatalf("MediaFilesForMedia(%s): %v", id, err)
	}
	if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: rows[id].LibraryID, Path: files[0].Path, Title: rows[id].Title, Container: "mkv", Codec: "hevc",
		Class: class, ContentFingerprint: files[0].ContentFingerprint, SizeBytes: sizeBytes, DurationSecondsHint: durationSeconds,
	}); err != nil {
		t.Fatal(err)
	}
}

func testQualityKbps(quality string) (int, bool) {
	kbps, ok := map[string]int{QualityHigh: 8192, QualityMedium: 20000, QualityLow: 1000}[quality]
	return kbps, ok
}

func estimateByQuality(t *testing.T, estimate PackEstimate) map[string]QualityEstimate {
	t.Helper()
	if len(estimate.Qualities) != len(Qualities) {
		t.Fatalf("qualities = %+v, want one per offered quality", estimate.Qualities)
	}
	out := map[string]QualityEstimate{}
	for i, q := range estimate.Qualities {
		if q.Quality != Qualities[i] {
			t.Fatalf("quality %d = %q, want %q", i, q.Quality, Qualities[i])
		}
		out[q.Quality] = q
	}
	return out
}

// TestEstimateSizesEachQuality covers the estimate math: Original is the
// summed source bytes and never transcodes; a reduced quality sizes a video
// item at its preset ceiling over its duration, never above its source, and
// keeps audio bytes as they are.
func TestEstimateSizesEachQuality(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	svc.SetQualityKbps(testQualityKbps)
	setEstimateFixture(t, st, "media-alpha", store.MediaClassVideo, 200_000_000, 100)
	setEstimateFixture(t, st, "media-archive", store.MediaClassAudio, 5_000_000, 200)
	scope := scopeFor(t, authService, "session-revealed")

	estimate, err := svc.Estimate(context.Background(), scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha,media-archive"})
	if err != nil {
		t.Fatalf("Estimate: %v", err)
	}
	if estimate.ItemCount != 2 || estimate.DurationSeconds != 300 {
		t.Fatalf("items/duration = %d/%d, want 2/300", estimate.ItemCount, estimate.DurationSeconds)
	}
	got := estimateByQuality(t, estimate)
	want := map[string]QualityEstimate{
		// 205 MB over 300 s.
		QualityOriginal: {Quality: QualityOriginal, Bytes: 205_000_000, Kbps: 5467},
		// 8192 kbps x 100 s = 102.4 MB, under the 200 MB source.
		QualityHigh: {Quality: QualityHigh, Bytes: 107_400_000, Kbps: 2864, WillTranscode: true},
		// 20000 kbps x 100 s = 250 MB is over the source, so the source size.
		QualityMedium: {Quality: QualityMedium, Bytes: 205_000_000, Kbps: 5467, WillTranscode: true},
		// 1000 kbps x 100 s = 12.5 MB.
		QualityLow: {Quality: QualityLow, Bytes: 17_500_000, Kbps: 467, WillTranscode: true},
	}
	for quality, w := range want {
		if got[quality] != w {
			t.Errorf("%s = %+v, want %+v", quality, got[quality], w)
		}
	}
	if entries := packRootEntries(t, svc); len(entries) != 0 {
		t.Fatalf("pack root entries = %v, want none: an estimate writes nothing", entries)
	}
	packs, err := st.OfflinePacksForProfile(context.Background(), scope.ProfileID)
	if err != nil || len(packs) != 0 {
		t.Fatalf("packs = %+v (%v), want none", packs, err)
	}
}

// TestEstimateAudioNeverTranscodes keeps audio bytes at every quality, so no
// quality reports a transcode and no bitrate is needed.
func TestEstimateAudioNeverTranscodes(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	setEstimateFixture(t, st, "media-alpha", store.MediaClassAudio, 4_000_000, 0)

	estimate, err := svc.Estimate(context.Background(), scopeFor(t, authService, "session-default"), BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if err != nil {
		t.Fatalf("Estimate: %v", err)
	}
	for quality, q := range estimateByQuality(t, estimate) {
		if q.Bytes != 4_000_000 || q.WillTranscode || q.Kbps != 0 {
			t.Errorf("%s = %+v, want 4 MB, no transcode, 0 kbps without a duration", quality, q)
		}
	}
}

// TestEstimateExcludesHiddenMedia: a season-style target whose resolver
// returns an episode the caller cannot see (or one that no longer exists)
// estimates only the episodes a build would pack, and a target of hidden
// Media only is refused as empty.
func TestEstimateExcludesHiddenMedia(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	setEstimateFixture(t, st, "media-alpha", store.MediaClassAudio, 1000, 10)
	setEstimateFixture(t, st, "media-archive", store.MediaClassAudio, 9000, 90)
	svc.RegisterResolver("season", resolverFunc(func(context.Context, string, store.LibraryFilter) (ResolvedTarget, error) {
		return ResolvedTarget{MediaIDs: []store.MediaID{"media-alpha", "media-archive", "media-unavailable"}, Label: "Season"}, nil
	}))
	scope := scopeFor(t, authService, "session-default")
	if visible, err := st.VisibleMediaBatch(context.Background(), []store.MediaID{"media-archive"}, scope.LibraryFilter()); err != nil || len(visible) != 0 {
		t.Fatalf("fixture: media-archive visible to the default session = %v (%v), want hidden", visible, err)
	}

	estimate, err := svc.Estimate(context.Background(), scope, BuildPackRequest{TargetKind: "season", TargetRef: "season-1"})
	if err != nil {
		t.Fatalf("Estimate: %v", err)
	}
	if estimate.ItemCount != 1 || estimate.DurationSeconds != 10 || estimateByQuality(t, estimate)[QualityOriginal].Bytes != 1000 {
		t.Fatalf("estimate = %+v, want only media-alpha", estimate)
	}

	revealed, err := svc.Estimate(context.Background(), scopeFor(t, authService, "session-revealed"), BuildPackRequest{TargetKind: "season", TargetRef: "season-1"})
	if err != nil || revealed.ItemCount != 2 {
		t.Fatalf("revealed estimate = %+v (%v), want both visible episodes", revealed, err)
	}

	_, err = svc.Estimate(context.Background(), scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-archive"})
	if !errors.Is(err, ErrEmptyTarget) {
		t.Fatalf("hidden-only estimate error = %v, want ErrEmptyTarget", err)
	}
}

func TestEstimateRefusesUnknownTargetKind(t *testing.T) {
	svc, authService, _, _ := newFixture(t)
	_, err := svc.Estimate(context.Background(), scopeFor(t, authService, "session-default"), BuildPackRequest{TargetKind: "nope", TargetRef: "x"})
	if !errors.Is(err, ErrUnknownTargetKind) {
		t.Fatalf("error = %v, want ErrUnknownTargetKind", err)
	}
}

func TestEstimateNeedsAPresetRateForVideo(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	setEstimateFixture(t, st, "media-alpha", store.MediaClassVideo, 1000, 10)
	_, err := svc.Estimate(context.Background(), scopeFor(t, authService, "session-default"), BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if !errors.Is(err, ErrNoQualityRate) {
		t.Fatalf("error = %v, want ErrNoQualityRate", err)
	}
}
