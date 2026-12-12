package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestPlaybackCacheLibraryBudgetRoundTripsAndClears(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	now := time.Unix(900, 0).UTC()
	got, err := st.PlaybackCacheLibraryBudgets(ctx)
	if err != nil || len(got) != 0 {
		t.Fatalf("initial budgets = %v, %v; want none", got, err)
	}
	for _, v := range []int64{500, 0} {
		v := v
		if err := st.SetPlaybackCacheLibraryBudget(ctx, "library-a", &v, now); err != nil {
			t.Fatalf("set %d: %v", v, err)
		}
		got, err = st.PlaybackCacheLibraryBudgets(ctx)
		if err != nil || len(got) != 1 || got["library-a"] != v {
			t.Fatalf("budgets after set %d = %v, %v", v, got, err)
		}
	}
	neg := int64(-1)
	if err := st.SetPlaybackCacheLibraryBudget(ctx, "library-a", &neg, now); err == nil {
		t.Fatal("negative budget accepted")
	}
	if err := st.SetPlaybackCacheLibraryBudget(ctx, "library-a", nil, now); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if got, err = st.PlaybackCacheLibraryBudgets(ctx); err != nil || len(got) != 0 {
		t.Fatalf("budgets after clear = %v, %v", got, err)
	}
}

func TestPlaybackRenditionReadyBytesForLibraryCountsOnlyThatLibrary(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	media, err := st.Media(ctx, "media-alpha", LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatalf("Media: %v", err)
	}
	base := time.Unix(900, 0).UTC()
	for _, r := range []struct {
		id     string
		status PlaybackRenditionStatus
		bytes  int64
	}{{"ready-a", PlaybackRenditionReady, 100}, {"ready-b", PlaybackRenditionReady, 250}, {"failed", PlaybackRenditionFailed, 900}} {
		if err := st.UpsertPlaybackRendition(ctx, PlaybackRendition{
			ID: PlaybackRenditionID(r.id), MediaID: media.ID, ContentFingerprint: "sha256:" + r.id,
			Kind: PlaybackRenditionKindHLS, Status: r.status, RungID: "480p", Codec: "h264", Height: 480,
			Bandwidth: 1_756_000, Path: filepath.Join(t.TempDir(), r.id), SizeBytes: r.bytes,
			CreatedAt: base, LastUsedAt: base,
		}); err != nil {
			t.Fatalf("Upsert %s: %v", r.id, err)
		}
	}
	if got, err := st.PlaybackRenditionReadyBytesForLibrary(ctx, media.LibraryID); err != nil || got != 350 {
		t.Fatalf("own Library ready bytes = %d, %v; want 350", got, err)
	}
	if got, err := st.PlaybackRenditionReadyBytesForLibrary(ctx, "library-elsewhere"); err != nil || got != 0 {
		t.Fatalf("other Library ready bytes = %d, %v; want 0", got, err)
	}
}
