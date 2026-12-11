package store

import (
	"path/filepath"
	"testing"
)

// TestImportMediaFileEditedInPlaceKeepsMedia: new bytes at a cataloged path (a
// re-tag or remux) keep the Media, its watch state, a locked title and the
// Version slot, while the old bytes go missing (CORE-0369).
func TestImportMediaFileEditedInPlaceKeepsMedia(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	filter := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}
	path := filepath.Join(t.TempDir(), "Night Harbor (2004).mkv")
	original := versionImport("library-local", path, "Night Harbor")
	media, _, err := st.ImportMediaFile(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{ProfileID: "profile-default", MediaID: media.ID, PositionSeconds: 600, DurationSeconds: 3600}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetMediaFieldLock(ctx, media.ID, "title", true, filter); err != nil {
		t.Fatal(err)
	}

	edited := versionImport("library-local", path, "night.harbor.retagged")
	edited.ContentFingerprint = HashMediaFilePath(path + "#retagged")
	edited.Container = "mp4"
	got, file, err := st.ImportMediaFile(ctx, edited)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != media.ID || file.MediaID != media.ID {
		t.Fatalf("edited file imported as Media %q, want %q kept", got.ID, media.ID)
	}
	if got.Title != "Night Harbor" {
		t.Fatalf("locked title = %q, want kept", got.Title)
	}
	if got.Container != "mp4" {
		t.Fatalf("container = %q, want the new bytes' probe facts", got.Container)
	}
	progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", media.ID)
	if err != nil || !ok || progress.PositionSeconds != 600 {
		t.Fatalf("watch state = %+v, %v, %v; want kept", progress, ok, err)
	}
	files, err := st.MediaFilesForMedia(ctx, media.ID, filter)
	if err != nil {
		t.Fatal(err)
	}
	live := 0
	for _, f := range files {
		if f.MissingAt.IsZero() {
			live++
			if f.ContentFingerprint != edited.ContentFingerprint {
				t.Fatalf("live file serves %q, want the edited bytes", f.ContentFingerprint)
			}
		}
	}
	if live != 1 {
		t.Fatalf("live files = %d (%+v), want 1", live, files)
	}
}

// TestImportMediaFileMoveKeepsMediaByFingerprint: the same bytes at a new path
// keep their Media, as before CORE-0369.
func TestImportMediaFileMoveKeepsMediaByFingerprint(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	root := t.TempDir()
	original := versionImport("library-local", filepath.Join(root, "a.mkv"), "Night Harbor")
	media, _, err := st.ImportMediaFile(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	moved := original
	moved.Path = filepath.Join(root, "moved", "a.mkv")
	got, _, err := st.ImportMediaFile(ctx, moved)
	if err != nil || got.ID != media.ID {
		t.Fatalf("moved file = %q, %v; want Media %q", got.ID, err, media.ID)
	}
}

// TestImportMediaFileCopyThenEditMintsNewMedia: when the old bytes still live
// at another path, new bytes at the old path are a new Media, whichever of the
// two files a scan reaches first, and no two files share one Media.
func TestImportMediaFileCopyThenEditMintsNewMedia(t *testing.T) {
	for _, copyFirst := range []bool{true, false} {
		name := "edited path first"
		if copyFirst {
			name = "copy first"
		}
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			ctx := t.Context()
			root := t.TempDir()
			original := versionImport("library-local", filepath.Join(root, "a.mkv"), "Night Harbor")
			media, _, err := st.ImportMediaFile(ctx, original)
			if err != nil {
				t.Fatal(err)
			}
			copied := original
			copied.Path = filepath.Join(root, "copy", "a.mkv")
			edited := original
			edited.ContentFingerprint = HashMediaFilePath(original.Path + "#edited")

			order := []ImportMediaFile{copied, edited}
			if !copyFirst {
				order = []ImportMediaFile{edited, copied}
			}
			ids := map[string]MediaID{}
			for _, imp := range order {
				got, _, err := st.ImportMediaFile(ctx, imp)
				if err != nil {
					t.Fatal(err)
				}
				ids[imp.Path] = got.ID
			}
			if ids[copied.Path] == ids[edited.Path] {
				t.Fatalf("copy and edited file share Media %q", ids[copied.Path])
			}
			if ids[copied.Path] != media.ID && ids[edited.Path] != media.ID {
				t.Fatalf("neither file kept Media %q: %v", media.ID, ids)
			}
			for path, id := range ids {
				files, err := st.MediaFilesForMedia(ctx, id, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}})
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range files {
					if f.MissingAt.IsZero() && f.Path != path {
						t.Fatalf("Media %q holds live %q besides %q", id, f.Path, path)
					}
				}
			}
		})
	}
}
