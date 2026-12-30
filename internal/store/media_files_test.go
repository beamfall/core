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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// TestMediaFileCopySidecarsAndPromotion verifies per-copy sidecar storage,
// replacement, promotion via promoteMediaFileCopiesTx, and cleanup when stale
// or missing copies are deleted (CORE-4299).
func TestMediaFileCopySidecarsAndPromotion(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSeeded(t)
	root := t.TempDir()
	origPath := filepath.Join(root, "A", "song.mp4")
	copyB := filepath.Join(root, "B", "song.mp4")
	copyC := filepath.Join(root, "C", "song.mp4")
	for _, p := range []string{origPath, copyB, copyC} {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("same song bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	imp := versionImport("library-local", origPath, "Song")
	imp.SizeBytes = int64(len("same song bytes"))
	imp.ModTime = time.Unix(1700000100, 0).UTC()
	imp.Sidecars = []MediaFileSidecarCaption{
		{RelPath: "song.en.srt", Kind: SidecarKindCaption, Format: "srt", Language: "en"},
	}
	if _, _, err := st.ImportMediaFile(ctx, imp); err != nil {
		t.Fatal(err)
	}

	impB := imp
	impB.Path = copyB
	impB.Sidecars = []MediaFileSidecarCaption{
		{RelPath: "song.zz.interactive", Kind: SidecarKindInteractive, Format: "interactive"},
		{RelPath: "song.fr.srt", Format: "srt", Language: "fr", Forced: true},
	}
	if _, _, err := st.ImportMediaFile(ctx, impB); err != nil {
		t.Fatal(err)
	}

	impC := imp
	impC.Path = copyC
	impC.Sidecars = []MediaFileSidecarCaption{
		{RelPath: "song.de.srt", Kind: SidecarKindCaption, Format: "srt", Language: "de"},
	}
	if _, _, err := st.ImportMediaFile(ctx, impC); err != nil {
		t.Fatal(err)
	}

	// Primary copy keeps its own sidecars; copies B and C each keep theirs sorted by rel_path.
	gotOrig, err := st.MediaFileSidecarCaptions(ctx, "", imp.ContentFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotOrig) != 1 || gotOrig[0].RelPath != "song.en.srt" {
		t.Fatalf("primary sidecars = %+v, want song.en.srt", gotOrig)
	}
	gotB, err := st.MediaFileCopySidecars(ctx, copyB)
	if err != nil {
		t.Fatal(err)
	}
	wantB := []MediaFileSidecarCaption{
		{RelPath: "song.fr.srt", Kind: SidecarKindCaption, Format: "srt", Language: "fr", Forced: true},
		{RelPath: "song.zz.interactive", Kind: SidecarKindInteractive, Format: "interactive"},
	}
	if len(gotB) != len(wantB) || gotB[0] != wantB[0] || gotB[1] != wantB[1] {
		t.Fatalf("copy B sidecars = %+v, want %+v", gotB, wantB)
	}

	// Re-importing copy C with updated sidecars full-replaces C's sidecars.
	impC.Sidecars = []MediaFileSidecarCaption{
		{RelPath: "song.es.srt", Kind: SidecarKindCaption, Format: "srt", Language: "es", SDH: true},
	}
	if _, _, err := st.ImportMediaFile(ctx, impC); err != nil {
		t.Fatal(err)
	}
	gotC, err := st.MediaFileCopySidecars(ctx, copyC)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotC) != 1 || gotC[0].RelPath != "song.es.srt" || !gotC[0].SDH {
		t.Fatalf("copy C updated sidecars = %+v, want song.es.srt SDH", gotC)
	}

	// Mark copy C missing directly: its copy row and copy sidecars go.
	if err := st.MarkMediaFileMissing(ctx, "library-local", copyC); err != nil {
		t.Fatal(err)
	}
	gotCAfterMissing, err := st.MediaFileCopySidecars(ctx, copyC)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotCAfterMissing) != 0 {
		t.Fatalf("copy C sidecars after MarkMediaFileMissing = %+v, want empty", gotCAfterMissing)
	}

	// Simulate origPath not seen since cutoff while copy B was seen:
	// promoteMediaFileCopiesTx promotes B onto media_file and replaces
	// media_file_sidecar_caption with B's sidecars.
	cutoff := time.Now().UTC().Add(time.Hour)
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media_file SET last_seen_at_ms = ? WHERE path = ?`, timeToMillis(cutoff.Add(-time.Minute)), origPath); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media_file_copy SET last_seen_at_ms = ? WHERE path = ?`, timeToMillis(cutoff.Add(time.Minute)), copyB); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkMissingMediaFilesNotSeenSince(ctx, "library-local", root, cutoff); err != nil {
		t.Fatal(err)
	}

	gotPromoted, err := st.MediaFileSidecarCaptions(ctx, "", imp.ContentFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotPromoted) != len(wantB) || gotPromoted[0] != wantB[0] || gotPromoted[1] != wantB[1] {
		t.Fatalf("promoted sidecars = %+v, want %+v", gotPromoted, wantB)
	}
	gotBAfterPromote, err := st.MediaFileCopySidecars(ctx, copyB)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotBAfterPromote) != 0 {
		t.Fatalf("copy B sidecars after promotion = %+v, want empty", gotBAfterPromote)
	}

	// Add a new copy D with NO sidecars, then promote D: primary's old sidecars
	// are cleared (always replace).
	copyD := filepath.Join(root, "D", "song.mp4")
	if err := os.MkdirAll(filepath.Dir(copyD), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyD, []byte("same song bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	impD := imp
	impD.Path = copyD
	impD.Sidecars = []MediaFileSidecarCaption{}
	if _, _, err := st.ImportMediaFile(ctx, impD); err != nil {
		t.Fatal(err)
	}
	cutoff2 := cutoff.Add(2 * time.Hour)
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media_file SET last_seen_at_ms = ? WHERE path = ?`, timeToMillis(cutoff2.Add(-time.Minute)), copyB); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media_file_copy SET last_seen_at_ms = ? WHERE path = ?`, timeToMillis(cutoff2.Add(time.Minute)), copyD); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkMissingMediaFilesNotSeenSince(ctx, "library-local", root, cutoff2); err != nil {
		t.Fatal(err)
	}
	gotPromotedEmpty, err := st.MediaFileSidecarCaptions(ctx, "", imp.ContentFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotPromotedEmpty) != 0 {
		t.Fatalf("promoted sidecars from sidecar-less copy D = %+v, want empty", gotPromotedEmpty)
	}
}

// TestImportMediaFilePartsCopyKeepsStoredPath verifies that importing a
// byte-identical copy of an existing Part group at another folder records the
// new paths in media_file_copy without flipping media_file.path (CORE-4298).
func TestImportMediaFilePartsCopyKeepsStoredPath(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSeeded(t)
	filter := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}
	root := t.TempDir()

	names := []string{"cd1.mkv", "cd2.mkv"}
	contents := [][]byte{[]byte("part one bytes"), []byte("part two bytes")}
	origPaths := make([]string, len(names))
	copyPaths := make([]string, len(names))
	fingerprints := make([]string, len(names))
	origModTime := time.Unix(1700000100, 0).UTC()
	copyModTime := time.Unix(1700000200, 0).UTC()

	for i, name := range names {
		origPaths[i] = filepath.Join(root, "A", name)
		copyPaths[i] = filepath.Join(root, "B", name)
		for _, p := range []string{origPaths[i], copyPaths[i]} {
			if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, contents[i], 0o600); err != nil {
				t.Fatal(err)
			}
		}
		fingerprints[i] = HashMediaFilePath(origPaths[i])
	}

	buildParts := func(paths []string, modTime time.Time) []ImportMediaFilePart {
		group := make([]ImportMediaFilePart, 0, len(paths))
		for i, p := range paths {
			file := versionImport("library-local", p, "Night Harbor")
			file.ContentFingerprint = fingerprints[i]
			file.SizeBytes = int64(len(contents[i]))
			file.ModTime = modTime
			group = append(group, ImportMediaFilePart{File: file, SourceOrdinal: i + 1})
		}
		return group
	}

	media, _, err := st.ImportMediaFileParts(ctx, buildParts(origPaths, origModTime))
	if err != nil {
		t.Fatal(err)
	}
	got, returnedFiles, err := st.ImportMediaFileParts(ctx, buildParts(copyPaths, copyModTime))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != media.ID {
		t.Fatalf("copied Parts imported as Media %q, want %q", got.ID, media.ID)
	}
	if len(returnedFiles) != len(origPaths) {
		t.Fatalf("returned files = %d, want %d", len(returnedFiles), len(origPaths))
	}
	for i, f := range returnedFiles {
		if f.Path != origPaths[i] {
			t.Fatalf("returned file[%d].Path = %q, want stored path %q", i, f.Path, origPaths[i])
		}
	}

	stored, err := st.MediaFilesForMedia(ctx, media.ID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != len(origPaths) {
		t.Fatalf("MediaFilesForMedia = %+v, want %d parts", stored, len(origPaths))
	}
	for i, f := range stored {
		if !f.MissingAt.IsZero() {
			t.Fatalf("stored part[%d] unexpectedly missing: %+v", i, f)
		}
		if f.Path != origPaths[i] || f.ContentFingerprint != fingerprints[i] || f.PartOrdinal != i {
			t.Fatalf("stored part[%d] = %+v, want path %q fp %q ordinal %d", i, f, origPaths[i], fingerprints[i], i)
		}
	}

	for i := range names {
		origLookup, err := st.MediaFileFingerprintByPath(ctx, origPaths[i])
		if err != nil {
			t.Fatal(err)
		}
		if !origLookup.OK || origLookup.FromCopy || origLookup.ContentFingerprint != fingerprints[i] {
			t.Fatalf("MediaFileFingerprintByPath(orig[%d]) = %+v, want OK=true FromCopy=false", i, origLookup)
		}
		copyLookup, err := st.MediaFileFingerprintByPath(ctx, copyPaths[i])
		if err != nil {
			t.Fatal(err)
		}
		if !copyLookup.OK || !copyLookup.FromCopy || copyLookup.MediaID != media.ID ||
			copyLookup.ContentFingerprint != fingerprints[i] ||
			copyLookup.SizeBytes != int64(len(contents[i])) || !copyLookup.ModTime.Equal(copyModTime) {
			t.Fatalf("MediaFileFingerprintByPath(copy[%d]) = %+v, want OK=true FromCopy=true fp=%q", i, copyLookup, fingerprints[i])
		}
	}
}

// TestAddMediaFileVersionCopyKeepsStoredPath verifies that AddMediaFileVersion
// with a fingerprint already live on disk at another path records the new path
// in media_file_copy without flipping media_file.path or its slot (CORE-4298).
func TestAddMediaFileVersionCopyKeepsStoredPath(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSeeded(t)
	filter := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}
	root := t.TempDir()

	primaryPath := filepath.Join(root, "A", "harbor-1080p.mkv")
	versionA := filepath.Join(root, "A", "harbor-4k.mkv")
	versionB := filepath.Join(root, "B", "harbor-4k.mkv")
	for _, entry := range []struct {
		path string
		data []byte
	}{
		{primaryPath, []byte("primary 1080p bytes")},
		{versionA, []byte("4k version bytes")},
		{versionB, []byte("4k version bytes")},
	} {
		if err := os.MkdirAll(filepath.Dir(entry.path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(entry.path, entry.data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	media, _, err := st.ImportMediaFile(ctx, versionImport("library-local", primaryPath, "Night Harbor"))
	if err != nil {
		t.Fatal(err)
	}

	fp4K := HashMediaFilePath(versionA)
	size4K := int64(len("4k version bytes"))
	modTimeA := time.Unix(1700000300, 0).UTC()
	modTimeB := time.Unix(1700000400, 0).UTC()

	if err := st.AddMediaFileVersion(ctx, media.ID, MediaFile{
		Path:               versionA,
		ContentFingerprint: fp4K,
		VersionLabel:       "4K",
		SizeBytes:          size4K,
		ModTime:            modTimeA,
	}, nil); err != nil {
		t.Fatalf("AddMediaFileVersion(A): %v", err)
	}

	if err := st.AddMediaFileVersion(ctx, media.ID, MediaFile{
		Path:               versionB,
		ContentFingerprint: fp4K,
		VersionLabel:       "4K-copy",
		PartOrdinal:        1,
		SizeBytes:          size4K,
		ModTime:            modTimeB,
	}, nil); err != nil {
		t.Fatalf("AddMediaFileVersion(B): %v", err)
	}

	stored, err := st.MediaFilesForMedia(ctx, media.ID, filter)
	if err != nil {
		t.Fatal(err)
	}
	var found4K *MediaFile
	for i := range stored {
		if stored[i].ContentFingerprint == fp4K {
			found4K = &stored[i]
			break
		}
	}
	if found4K == nil {
		t.Fatalf("4K version %q missing from MediaFilesForMedia: %+v", fp4K, stored)
	}
	if !found4K.MissingAt.IsZero() || found4K.Path != versionA || found4K.VersionLabel != "4K" || found4K.PartOrdinal != 0 {
		t.Fatalf("stored 4K version = %+v, want live path %q label %q ordinal 0", *found4K, versionA, "4K")
	}

	origLookup, err := st.MediaFileFingerprintByPath(ctx, versionA)
	if err != nil {
		t.Fatal(err)
	}
	if !origLookup.OK || origLookup.FromCopy || origLookup.ContentFingerprint != fp4K {
		t.Fatalf("MediaFileFingerprintByPath(A) = %+v, want OK=true FromCopy=false", origLookup)
	}
	copyLookup, err := st.MediaFileFingerprintByPath(ctx, versionB)
	if err != nil {
		t.Fatal(err)
	}
	if !copyLookup.OK || !copyLookup.FromCopy || copyLookup.MediaID != media.ID ||
		copyLookup.ContentFingerprint != fp4K || copyLookup.SizeBytes != size4K || !copyLookup.ModTime.Equal(modTimeB) {
		t.Fatalf("MediaFileFingerprintByPath(B) = %+v, want OK=true FromCopy=true fp=%q", copyLookup, fp4K)
	}
}
