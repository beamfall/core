package store

import (
	"os"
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

// TestMediaFileFingerprintFallsBackToRecordedCopy verifies that
// MediaFileFingerprintByPath and MediaFileFingerprintInLibrary fall back to
// media_file_copy joined to a live media_file row, returning FromCopy=true and
// zero Identity while respecting the library filter (CORE-4297).
func TestMediaFileFingerprintFallsBackToRecordedCopy(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	root := t.TempDir()
	origPath := filepath.Join(root, "orig.mkv")
	copyPath := filepath.Join(root, "copy", "orig.mkv")
	for _, p := range []string{origPath, copyPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("copy bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	imp := versionImport("library-local", origPath, "Night Harbor")
	imp.SizeBytes = int64(len("copy bytes"))
	imp.ModTime = time.Unix(1700000123, 0).UTC()
	media, _, err := st.ImportMediaFile(ctx, imp)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordMediaFileIdentity(ctx, "library-local", origPath, imp.ContentFingerprint, FileIdentity{Device: 1, Inode: 42, CtimeNS: 99}); err != nil {
		t.Fatal(err)
	}
	copyImp := imp
	copyImp.Path = copyPath
	copyImp.ModTime = time.Unix(1700000456, 0).UTC()
	if _, _, err := st.ImportMediaFile(ctx, copyImp); err != nil {
		t.Fatal(err)
	}

	got, err := st.MediaFileFingerprintByPath(ctx, copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !got.OK || !got.FromCopy || got.MediaID != media.ID || got.ContentFingerprint != imp.ContentFingerprint ||
		got.SizeBytes != copyImp.SizeBytes || !got.ModTime.Equal(copyImp.ModTime) || got.Identity != (FileIdentity{}) {
		t.Fatalf("MediaFileFingerprintByPath(copy) = %+v", got)
	}
	inLib, err := st.MediaFileFingerprintInLibrary(ctx, "library-local", copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if inLib != got {
		t.Fatalf("MediaFileFingerprintInLibrary(copy) = %+v, want %+v", inLib, got)
	}
	other, err := st.CreateLibrary(ctx, "Other", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	otherLib, err := st.MediaFileFingerprintInLibrary(ctx, other.ID, copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if otherLib.OK {
		t.Fatalf("MediaFileFingerprintInLibrary(other) = %+v, want OK=false", otherLib)
	}
	origGot, err := st.MediaFileFingerprintByPath(ctx, origPath)
	if err != nil {
		t.Fatal(err)
	}
	if !origGot.OK || origGot.FromCopy {
		t.Fatalf("MediaFileFingerprintByPath(orig) = %+v, want OK=true FromCopy=false", origGot)
	}

	// If the backing media_file row is marked missing, the copy lookup misses too.
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media_file SET missing_at_ms = 1 WHERE path = ?`, origPath); err != nil {
		t.Fatal(err)
	}
	afterMissing, err := st.MediaFileFingerprintByPath(ctx, copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if afterMissing.OK {
		t.Fatalf("MediaFileFingerprintByPath(copy) after missing = %+v, want OK=false", afterMissing)
	}
}
