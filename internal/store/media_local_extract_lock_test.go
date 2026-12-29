package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A manual lock on a curated photo field must survive a rescan that extracts a
// different value, and clearing the lock must let the next scan value replace
// it (CORE-4201).
func TestApplyLocalExtractionHonoursManualFieldLocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	root := t.TempDir()
	lib, err := st.CreateLibraryWithRoots(ctx, "Photos", false, "", "profile-default", []string{root}, "")
	if err != nil {
		t.Fatal(err)
	}
	const fp = "sha256:photolock1"
	media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: lib.ID, Path: filepath.Join(root, "a.jpg"), ContentFingerprint: fp,
		Title: "a", Class: MediaClassVideo, DurationSecondsHint: 1, Container: "mov", Codec: "hevc",
	})
	if err != nil {
		t.Fatal(err)
	}
	day1 := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	day2 := time.Date(2026, 6, 7, 8, 9, 10, 0, time.UTC)
	scan := func(date time.Time, caption, keywords string, rating float64) {
		t.Helper()
		err := st.ApplyLocalExtraction(ctx, LocalExtractionInput{
			LibraryID: lib.ID, MediaID: media.ID, ContentFingerprint: fp,
			FieldBatches: [][]MediaField{{
				{Name: "capture-date", Type: EntityFieldDate, Date: date},
				{Name: "caption", Type: EntityFieldText, Text: caption},
				{Name: "keywords", Type: EntityFieldText, Text: keywords},
				{Name: "rating", Type: EntityFieldNumber, Number: rating},
			}},
		})
		if err != nil {
			t.Fatalf("ApplyLocalExtraction: %v", err)
		}
	}
	read := func() map[string]MediaField {
		t.Helper()
		fields, err := st.MediaFields(ctx, media.ID, LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]MediaField{}
		for _, f := range fields {
			out[f.Name] = f
		}
		return out
	}

	scan(day1, "first", "a,b", 3)
	names := []string{"capture-date", "caption", "keywords", "rating"}
	for _, name := range names {
		if _, err := st.SetMediaFieldLock(ctx, media.ID, name, true, LibraryFilter{AllLibraries: true}); err != nil {
			t.Fatalf("lock %s: %v", name, err)
		}
	}
	scan(day2, "second", "c", 5)
	got := read()
	if !got["capture-date"].Date.Equal(day1) || got["caption"].Text != "first" ||
		got["keywords"].Text != "a,b" || got["rating"].Number != 3 {
		t.Fatalf("locked fields changed by rescan: %+v", got)
	}
	for _, name := range names {
		if _, err := st.SetMediaFieldLock(ctx, media.ID, name, false, LibraryFilter{AllLibraries: true}); err != nil {
			t.Fatalf("unlock %s: %v", name, err)
		}
	}
	scan(day2, "second", "c", 5)
	got = read()
	if !got["capture-date"].Date.Equal(day2) || got["caption"].Text != "second" ||
		got["keywords"].Text != "c" || got["rating"].Number != 5 {
		t.Fatalf("unlocked fields not replaced by rescan: %+v", got)
	}
}
