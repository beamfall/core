package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// A Library root that is a filesystem or drive root ("/" or "D:\") already ends
// in a path separator, so the missing pass must not double it: the files under
// such a root go missing like the files under any other root.
func TestMarkMissingMediaFilesNotSeenSinceFilesystemRoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	library := createRetentionLibrary(t, st, "Root library")
	root := string(filepath.Separator)
	if vol := filepath.VolumeName(t.TempDir()); vol != "" {
		root = vol + root
	}
	path := filepath.Join(root, "movies", "clip.mp4")
	if _, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: library.ID, Path: path, Title: "clip", Container: "mp4", Codec: "h264",
		ContentFingerprint: "sha256:fs-root-clip", Class: MediaClassVideo, DurationSecondsHint: 60,
	}); err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	if err := st.MarkMissingMediaFilesNotSeenSince(ctx, library.ID, root, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("MarkMissingMediaFilesNotSeenSince: %v", err)
	}
	found := false
	if err := st.ForEachMediaFileForLibrary(ctx, library.ID, func(file MediaFile) error {
		found = found || file.Path == path
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatalf("file %q under root %q still live after the missing pass", path, root)
	}
}
