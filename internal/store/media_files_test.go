package store

import (
	"path/filepath"
	"testing"
	"time"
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

// TestImportMediaFilePartsEditedInPlaceKeepsMedia: a Part group whose files are
// all remuxed in place keeps its Media, as a single file does (CORE-0369).
func TestImportMediaFilePartsEditedInPlaceKeepsMedia(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	root := t.TempDir()
	parts := func(suffix string) []ImportMediaFilePart {
		var group []ImportMediaFilePart
		for i, name := range []string{"cd1.mkv", "cd2.mkv"} {
			file := versionImport("library-local", filepath.Join(root, name), "Night Harbor")
			file.ContentFingerprint = HashMediaFilePath(file.Path + suffix)
			group = append(group, ImportMediaFilePart{File: file, SourceOrdinal: i + 1})
		}
		return group
	}
	media, _, err := st.ImportMediaFileParts(ctx, parts(""))
	if err != nil {
		t.Fatal(err)
	}
	got, files, err := st.ImportMediaFileParts(ctx, parts("#remuxed"))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != media.ID {
		t.Fatalf("remuxed Parts imported as Media %q, want %q kept", got.ID, media.ID)
	}
	for _, file := range files {
		if file.MediaID != media.ID {
			t.Fatalf("Part %q on Media %q, want %q", file.Path, file.MediaID, media.ID)
		}
	}
}

// TestMergeKeepAsVersionEditedInPlaceTakesSlot: a quality candidate at the path
// of the Media's own live file is that file edited in place: it takes the
// file's slot and nothing is demoted to a kept Version (CORE-0369).
func TestMergeKeepAsVersionEditedInPlaceTakesSlot(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "Night Harbor (2004).mkv")
	media, _, err := st.ImportMediaFile(ctx, versionImport("library-local", path, "Night Harbor"))
	if err != nil {
		t.Fatal(err)
	}
	candidate := QualityCandidate{ContentFingerprint: HashMediaFilePath(path + "#remuxed"), Path: path, VideoHeight: 1080}
	promoted, err := st.MergeKeepAsVersion(ctx, "library-local", media.ID, 720, candidate, time.Now().UTC())
	if err != nil {
		t.Fatalf("MergeKeepAsVersion in place: %v", err)
	}
	if !promoted {
		t.Fatal("in-place candidate should hold the active default slot")
	}
	if labels := versionLabels(t, st, media.ID); len(labels) != 1 || labels[candidate.ContentFingerprint] != "" {
		t.Fatalf("live Versions = %v, want only the edited bytes in the default slot", labels)
	}
}

// TestImportMediaFileAtProvisionalTeePathMintsNewMedia: a provisional
// placeholder is not prior bytes, so a file imported at its tee path never
// takes over the in-flight provisional Media (CORE-0369).
func TestImportMediaFileAtProvisionalTeePathMintsNewMedia(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	tee := filepath.Join(t.TempDir(), "episode.partial")
	provisional, err := st.CreateProvisionalMedia(ctx, ProvisionalMedia{
		LibraryID: "library-local", GUID: "guid-in-place", Title: "Episode", TeePath: tee, Class: MediaClassVideo,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := st.ImportMediaFile(ctx, versionImport("library-local", tee, "Episode"))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == provisional {
		t.Fatalf("import at the tee path joined provisional Media %q", provisional)
	}
}

// TestEncryptedLibraryEditedInPlaceUnchanged: an Encrypted Library keeps its
// own identity rules, so new bytes at a path still mint a new Media there
// (CORE-0369 leaves the encrypted plane unchanged).
func TestEncryptedLibraryEditedInPlaceUnchanged(t *testing.T) {
	ctx := t.Context()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	libraryID := LibraryID("library-local")
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, encryptedImport(libraryID, "sha256:encrypted-original", "/enc/harbor.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	edited, _, err := st.ImportMediaFile(ctx, encryptedImport(libraryID, "sha256:encrypted-retagged", "/enc/harbor.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if edited.ID == media.ID {
		t.Fatalf("encrypted in-place edit kept Media %q; the encrypted plane must stay unchanged", media.ID)
	}
}
