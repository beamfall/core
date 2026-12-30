package store_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
)

// liveFileAt returns the live media_file row cataloged at path in library-local.
func liveFileAt(t *testing.T, st *store.Store, path string) store.MediaFile {
	t.Helper()
	files, err := st.MediaFilesForLibrary(context.Background(), "library-local")
	if err != nil {
		t.Fatalf("MediaFilesForLibrary: %v", err)
	}
	for _, file := range files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("no live media file at %q in %#v", path, files)
	return store.MediaFile{}
}

func contentFingerprint(t *testing.T, path string) string {
	t.Helper()
	fingerprint, err := store.SampleMediaFileContentChecked(t.Context(), path, nil)
	if err != nil {
		t.Fatalf("sample fingerprint for %q: %v", path, err)
	}
	return fingerprint
}

func importFromOutside(t *testing.T, st *store.Store, root string, filter store.LibraryFilter, name, payload string) store.ManagedPath {
	t.Helper()
	token, err := st.RegisterImportSource("session-import", writeOutOfLibrarySource(t, name, payload))
	if err != nil {
		t.Fatalf("RegisterImportSource: %v", err)
	}
	imported, err := st.ImportManagedFile(context.Background(), "session-import", "library-local", token, root, "mkv", "h264", store.MediaClassVideo, filter)
	if err != nil {
		t.Fatalf("ImportManagedFile(%s): %v", name, err)
	}
	return imported
}

// TestManagedImportIdentityFollowsContent proves managed import fingerprints the
// admitted bytes, not the path: the same bytes imported under two names resolve
// to one Media, and new bytes at a reused name get a new identity.
func TestManagedImportIdentityFollowsContent(t *testing.T) {
	t.Parallel()
	t.Run("same bytes at a second path are refused", func(t *testing.T) {
		st, root, filter := importStageHarness(t)
		first := importFromOutside(t, st, root, filter, "first.mkv", "identical-bytes")
		firstFile := liveFileAt(t, st, first.Path)
		if want := contentFingerprint(t, first.Path); firstFile.ContentFingerprint != want {
			t.Fatalf("first fingerprint = %q, want content hash %q", firstFile.ContentFingerprint, want)
		}
		firstMedia, err := st.Media(context.Background(), firstFile.MediaID, filter)
		if err != nil {
			t.Fatalf("Media: %v", err)
		}

		token, err := st.RegisterImportSource("session-import", writeOutOfLibrarySource(t, "second.mkv", "identical-bytes"))
		if err != nil {
			t.Fatalf("RegisterImportSource: %v", err)
		}
		_, err = st.ImportManagedFile(context.Background(), "session-import", "library-local", token, root, "mkv", "h264", store.MediaClassVideo, filter)
		var validation store.ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("duplicate import err = %v, want ValidationError", err)
		}
		if _, statErr := os.Lstat(filepath.Join(root, "second.mkv")); !os.IsNotExist(statErr) {
			t.Fatalf("refused import left a file at the second path: %v", statErr)
		}
		after := liveFileAt(t, st, first.Path)
		if after.MediaID != firstFile.MediaID || after.ContentFingerprint != firstFile.ContentFingerprint {
			t.Fatalf("first row after refused import = %#v, want %#v", after, firstFile)
		}
		media, err := st.Media(context.Background(), firstFile.MediaID, filter)
		if err != nil {
			t.Fatalf("Media after refused import: %v", err)
		}
		if media.LibraryID != firstMedia.LibraryID {
			t.Fatalf("first media library = %q, want %q", media.LibraryID, firstMedia.LibraryID)
		}
	})

	t.Run("same bytes as a legacy row are refused", func(t *testing.T) {
		ctx := t.Context()
		st, root, filter := importStageHarness(t)
		path := filepath.Join(root, "legacy.mkv")
		const payload = "legacy content"
		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		legacy, err := store.HashMediaFileContent(path)
		if err != nil {
			t.Fatal(err)
		}
		_, firstFile, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: "library-local", Path: path, Title: "Legacy", Container: "mkv", Codec: "h264",
			ContentFingerprint: legacy,
		})
		if err != nil {
			t.Fatal(err)
		}
		source, err := st.RegisterImportSource("session-import", writeOutOfLibrarySource(t, "duplicate.mkv", payload))
		if err != nil {
			t.Fatal(err)
		}
		_, err = st.ImportManagedFile(ctx, "session-import", "library-local", source, root, "mkv", "h264", store.MediaClassVideo, filter)
		var validation store.ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("duplicate of legacy file: %v, want validation error", err)
		}
		if _, err := os.Stat(filepath.Join(root, "duplicate.mkv")); !os.IsNotExist(err) {
			t.Fatalf("duplicate path still exists: %v", err)
		}
		if after := liveFileAt(t, st, path); after.MediaID != firstFile.MediaID || after.ContentFingerprint != legacy {
			t.Fatalf("legacy row = %+v, want unchanged from %+v", after, firstFile)
		}
	})

	t.Run("same bytes as a trashed file are refused and the trashed file restores", func(t *testing.T) {
		st, root, filter := importStageHarness(t)
		first := importFromOutside(t, st, root, filter, "first.mkv", "trashed-bytes")
		firstFile := liveFileAt(t, st, first.Path)
		trashed, err := st.DeleteManagedPath(context.Background(), "library-local", first.Path, filter, time.Unix(1700000000, 0))
		if err != nil {
			t.Fatalf("DeleteManagedPath: %v", err)
		}

		token, err := st.RegisterImportSource("session-import", writeOutOfLibrarySource(t, "second.mkv", "trashed-bytes"))
		if err != nil {
			t.Fatalf("RegisterImportSource: %v", err)
		}
		_, err = st.ImportManagedFile(context.Background(), "session-import", "library-local", token, root, "mkv", "h264", store.MediaClassVideo, filter)
		var validation store.ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("import of trashed content err = %v, want ValidationError", err)
		}
		if _, statErr := os.Lstat(filepath.Join(root, "second.mkv")); !os.IsNotExist(statErr) {
			t.Fatalf("refused import left a file at the second path: %v", statErr)
		}

		if _, err := st.RestoreManagedPath(context.Background(), "library-local", trashed.TrashID, filter, time.Unix(1700000001, 0)); err != nil {
			t.Fatalf("RestoreManagedPath: %v", err)
		}
		restored := liveFileAt(t, st, first.Path)
		if restored.MediaID != firstFile.MediaID || restored.ContentFingerprint != firstFile.ContentFingerprint {
			t.Fatalf("restored row = %#v, want %#v", restored, firstFile)
		}
	})

	t.Run("changed bytes at a reused path get new identity", func(t *testing.T) {
		st, root, filter := importStageHarness(t)
		original := importFromOutside(t, st, root, filter, "reused.mkv", "original-bytes")
		originalFile := liveFileAt(t, st, original.Path)
		if _, err := st.DeleteManagedPath(context.Background(), "library-local", original.Path, filter, time.Unix(1700000000, 0)); err != nil {
			t.Fatalf("DeleteManagedPath: %v", err)
		}

		replacement := importFromOutside(t, st, root, filter, "reused.mkv", "replacement-bytes")
		if replacement.Path != original.Path {
			t.Fatalf("replacement path = %q, want reused %q", replacement.Path, original.Path)
		}
		replacementFile := liveFileAt(t, st, replacement.Path)
		if want := contentFingerprint(t, replacement.Path); replacementFile.ContentFingerprint != want {
			t.Fatalf("replacement fingerprint = %q, want content hash %q", replacementFile.ContentFingerprint, want)
		}
		if replacementFile.ContentFingerprint == originalFile.ContentFingerprint {
			t.Fatalf("replacement kept the original fingerprint %q", originalFile.ContentFingerprint)
		}
		if replacementFile.MediaID == originalFile.MediaID {
			t.Fatalf("replacement kept the original media %q", originalFile.MediaID)
		}
	})
}

func TestManagedReimportMatchingLegacyStatsSkipsFingerprinting(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, root, filter := importStageHarness(t)
	const name, payload = "legacy.mkv", "legacy content"
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := store.HashMediaFileContent(path)
	if err != nil {
		t.Fatal(err)
	}
	mtime := time.Unix(1700000000, 0)
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "Legacy", Container: "mkv", Codec: "h264",
		ContentFingerprint: fingerprint, SizeBytes: int64(len(payload)), ModTime: mtime,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	st.SetManagedImportCatalogHookForTest(func() {
		// Set the matching mtime before the catalog admission observes the inode.
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	})
	importFromOutside(t, st, root, filter, name, payload)
	result, err := scan.Scan(ctx, st, nil, nil, nil, nil, nil, scan.Request{LibraryID: "library-local", Root: root})
	if err != nil || result.FilesSeen != 1 {
		t.Fatalf("scan = %+v, err = %v, want one file seen", result, err)
	}
	file := liveFileAt(t, st, path)
	// Either fingerprint read path also computes OSHash. It stays empty
	// here because the scan took the zero-read stats fast path.
	if file.OSHash != "" || file.ContentFingerprint != fingerprint || file.MediaID != media.ID || !file.ModTime.Equal(mtime) {
		t.Fatalf("file after matching-stat rescan = %+v, want unchanged identity and no hashes read", file)
	}
}

func TestManagedImportReusesSoftTrashedLegacyIdentity(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, root, filter := importStageHarness(t)
	const name = "legacy.mkv"
	const payload = "soft-trashed legacy content"
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy, err := store.HashMediaFileContent(path)
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "Legacy", Container: "mkv", Codec: "h264",
		ContentFingerprint: legacy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(ctx, media.ID, filter); err != nil {
		t.Fatal(err)
	}
	before, err := st.TrashedMediaList(ctx, filter)
	if err != nil || len(before) != 1 || before[0].ID != media.ID {
		t.Fatalf("trash before reimport = %+v, err = %v; want %s", before, err, media.ID)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	imported := importFromOutside(t, st, root, filter, name, payload)
	if imported.Path != path {
		t.Fatalf("imported path = %q, want %q", imported.Path, path)
	}
	if digest, err := store.HashMediaFileContent(path); err != nil || digest != legacy {
		t.Fatalf("replacement digest = %q, err = %v; want %q", digest, err, legacy)
	}
	after, err := st.TrashedMediaList(ctx, filter)
	if err != nil || len(after) != 1 || after[0].ID != media.ID || !after[0].TrashedAt.Equal(before[0].TrashedAt) {
		t.Fatalf("trash after reimport = %+v, err = %v; want original Media and trash timestamp from %+v", after, err, before)
	}
	if err := st.RestoreMedia(ctx, media.ID, filter); err != nil {
		t.Fatalf("restore reimported Media: %v", err)
	}
	if file := liveFileAt(t, st, path); file.MediaID != media.ID || file.ContentFingerprint != legacy {
		t.Fatalf("replacement row = %+v; want original Media %s and fingerprint %s", file, media.ID, legacy)
	}
}

func TestManagedConvertIdentityFollowsContent(t *testing.T) {
	t.Parallel()
	st, root, filter := importStageHarness(t)
	imported := importFromOutside(t, st, root, filter, "clip.mkv", "convert-source")
	result, err := st.ConvertManagedFile(context.Background(), "library-local", imported.Path, "h264-mp4",
		&fakeConverter{container: "mp4"}, filter, claimConvertLease(t, st), time.Unix(1700000000, 0))
	if err != nil {
		t.Fatalf("ConvertManagedFile: %v", err)
	}
	files, err := st.MediaFilesForLibrary(context.Background(), "library-local")
	if err != nil {
		t.Fatalf("MediaFilesForLibrary: %v", err)
	}
	var converted *store.MediaFile
	for i := range files {
		if files[i].MediaID == result.Converted.ID {
			converted = &files[i]
		}
	}
	if converted == nil {
		t.Fatalf("no live file for converted media %q", result.Converted.ID)
	}
	stored, err := st.MediaFileFingerprintByPath(t.Context(), converted.Path)
	if err != nil || !stored.OK || stored.SizeBytes != 0 || !stored.ModTime.IsZero() {
		t.Fatalf("conversion must leave stats for the first scan: %+v, err = %v", stored, err)
	}
	if want := contentFingerprint(t, converted.Path); converted.ContentFingerprint != want {
		t.Fatalf("converted fingerprint = %q, want content hash %q", converted.ContentFingerprint, want)
	}
}
