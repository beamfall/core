package offlinepack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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

// testQualityKbps splits each test rate into a video ceiling and an audio
// rate; the estimate sizes a transcode at their sum.
func testQualityKbps(quality string) (QualityRate, bool) {
	rate, ok := map[string]QualityRate{
		QualityHigh:   {VideoKbps: 8000, AudioKbps: 192},
		QualityMedium: {VideoKbps: 19840, AudioKbps: 160},
		QualityLow:    {VideoKbps: 872, AudioKbps: 128},
	}[quality]
	return rate, ok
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
		QualityHigh: {Quality: QualityHigh, Bytes: 107_400_000, Kbps: 2864, VideoKbps: 8000, AudioKbps: 192, WillTranscode: true},
		// 20000 kbps x 100 s = 250 MB is over the source, so the source size.
		QualityMedium: {Quality: QualityMedium, Bytes: 205_000_000, Kbps: 5467, VideoKbps: 19840, AudioKbps: 160, WillTranscode: true},
		// 1000 kbps x 100 s = 12.5 MB.
		QualityLow: {Quality: QualityLow, Bytes: 17_500_000, Kbps: 467, VideoKbps: 872, AudioKbps: 128, WillTranscode: true},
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

// importEstimateEpisode imports a new video Media into libraryID with a
// recorded size and duration, standing in for one episode of a season.
func importEstimateEpisode(t *testing.T, st *store.Store, libraryID store.LibraryID, name string, sizeBytes int64, durationSeconds int) store.MediaID {
	t.Helper()
	path := filepath.Join(t.TempDir(), name+".mkv")
	if err := os.WriteFile(path, []byte("bytes-"+name), 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID: libraryID, Path: path, Title: name, Container: "mkv", Codec: "hevc", Class: store.MediaClassVideo,
		ContentFingerprint: "fp-" + name, SizeBytes: sizeBytes, DurationSecondsHint: durationSeconds,
	})
	if err != nil {
		t.Fatal(err)
	}
	return media.ID
}

// TestEstimateSumsAMultiEpisodeSeason: a season target of several video
// episodes sums each episode's own estimate at every quality, in one batched
// file read, and reports each reduced quality's preset video and audio rate.
func TestEstimateSumsAMultiEpisodeSeason(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	svc.SetQualityKbps(testQualityKbps)
	setEstimateFixture(t, st, "media-alpha", store.MediaClassVideo, 300_000_000, 600)
	rows, err := st.VisibleMediaBatch(context.Background(), []store.MediaID{"media-alpha"}, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	library := rows["media-alpha"].LibraryID
	episode2 := importEstimateEpisode(t, st, library, "episode-2", 400_000_000, 1200)
	episode3 := importEstimateEpisode(t, st, library, "episode-3", 10_000_000, 600)
	members := []store.MediaID{"media-alpha", episode2, episode3}
	svc.RegisterResolver("season", resolverFunc(func(context.Context, string, store.LibraryFilter) (ResolvedTarget, error) {
		return ResolvedTarget{MediaIDs: members, Label: "Season 1"}, nil
	}))
	batched := &countingBatchStore{Store: st}
	svc.store = batched

	estimate, err := svc.Estimate(context.Background(), scopeFor(t, authService, "session-default"), BuildPackRequest{TargetKind: "season", TargetRef: "season-1"})
	if err != nil {
		t.Fatalf("Estimate: %v", err)
	}
	if batched.batchCalls != 1 || batched.perItemCalls != 0 {
		t.Fatalf("file reads: %d batch, %d per item; want one batch read", batched.batchCalls, batched.perItemCalls)
	}
	if estimate.ItemCount != 3 || estimate.DurationSeconds != 2400 {
		t.Fatalf("items/duration = %d/%d, want 3/2400", estimate.ItemCount, estimate.DurationSeconds)
	}
	got := estimateByQuality(t, estimate)
	// High is 8192 kbps = 1.024 MB/s: 614.4 MB + 1228.8 MB capped at 400 MB,
	// and episode 3's 10 MB source is under its 614.4 MB ceiling.
	high := got[QualityHigh]
	if high.Bytes != 300_000_000+400_000_000+10_000_000 || high.VideoKbps != 8000 || high.AudioKbps != 192 || !high.WillTranscode {
		t.Errorf("high = %+v, want every episode at its source, 8000/192 kbps", high)
	}
	// Low is 1000 kbps = 125 kB/s: 75 MB + 150 MB + 10 MB (source).
	low := got[QualityLow]
	if low.Bytes != 75_000_000+150_000_000+10_000_000 || low.VideoKbps != 872 || low.AudioKbps != 128 {
		t.Errorf("low = %+v, want 235 MB at 872/128 kbps", low)
	}
	if original := got[QualityOriginal]; original.Bytes != 710_000_000 || original.VideoKbps != 0 || original.AudioKbps != 0 || original.WillTranscode {
		t.Errorf("original = %+v, want 710 MB of source and no preset", original)
	}
}

// countingBatchStore counts the estimate's file reads, so a test can prove
// they are one batch rather than one query per item.
type countingBatchStore struct {
	*store.Store
	batchCalls   int
	perItemCalls int
}

func (c *countingBatchStore) MediaVersionFilesBatch(ctx context.Context, ids []store.MediaID, filter store.LibraryFilter) (map[store.MediaID]store.MediaVersionFiles, error) {
	c.batchCalls++
	return c.Store.MediaVersionFilesBatch(ctx, ids, filter)
}

func (c *countingBatchStore) MediaFilesForMedia(ctx context.Context, id store.MediaID, filter store.LibraryFilter) ([]store.MediaFile, error) {
	c.perItemCalls++
	return c.Store.MediaFilesForMedia(ctx, id, filter)
}

func (c *countingBatchStore) MediaVersionPartCount(ctx context.Context, id store.MediaID, label string) (int, error) {
	c.perItemCalls++
	return c.Store.MediaVersionPartCount(ctx, id, label)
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
