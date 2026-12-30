package store

import (
	"context"
	"testing"
	"time"
)

// TestMediaFileReadersReturnStoredSizeAndMTime: the upserts persist size_bytes
// and mtime_ms, so both readers must hand them back instead of zero (CORE-0555).
func TestMediaFileReadersReturnStoredSizeAndMTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	filter := LibraryFilter{AllLibraries: true, Revealed: true}

	mediaID, err := CreateManualMediaFixture(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	primary, err := st.PrimaryMediaFile(ctx, mediaID, filter)
	if err != nil {
		t.Fatal(err)
	}
	wantMTime := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	primary.SizeBytes = 123_456
	primary.ModTime = wantMTime
	if err := st.upsertMediaFile(ctx, primary, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	got, err := st.PrimaryMediaFile(ctx, mediaID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if got.SizeBytes != 123_456 || !got.ModTime.Equal(wantMTime) {
		t.Fatalf("PrimaryMediaFile size/mtime = %d/%v, want 123456/%v", got.SizeBytes, got.ModTime, wantMTime)
	}
	files, err := st.MediaFilesForMedia(ctx, mediaID, filter)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.ContentFingerprint != primary.ContentFingerprint {
			continue
		}
		if file.SizeBytes != 123_456 || !file.ModTime.Equal(wantMTime) {
			t.Fatalf("MediaFilesForMedia size/mtime = %d/%v, want 123456/%v", file.SizeBytes, file.ModTime, wantMTime)
		}
		return
	}
	t.Fatalf("MediaFilesForMedia = %#v, missing fingerprint %s", files, primary.ContentFingerprint)
}
