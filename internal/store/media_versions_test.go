package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func versionImport(libraryID LibraryID, path, title string) ImportMediaFile {
	return ImportMediaFile{
		LibraryID:          libraryID,
		Path:               path,
		Title:              title,
		Container:          "mkv",
		Codec:              "hevc",
		Class:              MediaClassVideo,
		ContentFingerprint: HashMediaFilePath(path),
		Streams:            []MediaFileStream{{Index: 0, Type: "video", Codec: "hevc"}},
	}
}

func versionLabels(t *testing.T, st *Store, mediaID MediaID) map[string]string {
	t.Helper()
	files, err := st.MediaFilesForMedia(context.Background(), mediaID, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}})
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{}
	for _, f := range files {
		labels[filepath.Base(f.Path)] = f.VersionLabel
	}
	return labels
}

// TestImportMediaFileVersionGroupsFilesOfOneTitle: a 4K file joins the 1080p
// file's Media as a labelled Version, and a re-scan keeps both slots.
func TestImportMediaFileVersionGroupsFilesOfOneTitle(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	anchorPath := filepath.Join(root, "Night Harbor (2004) - 1080p.mkv")
	media, anchor, err := st.ImportMediaFile(ctx, versionImport("library-local", anchorPath, "Night Harbor"))
	if err != nil {
		t.Fatal(err)
	}
	uhdPath := filepath.Join(root, "Night Harbor (2004) - 4K.mkv")
	req := MediaVersionImport{
		MediaID:           media.ID,
		File:              versionImport("library-local", uhdPath, "Night Harbor"),
		Label:             "4K",
		AnchorFingerprint: anchor.ContentFingerprint,
		AnchorLabel:       "1080p",
	}
	file, err := st.ImportMediaFileVersion(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if file.MediaID != media.ID || file.VersionLabel != "4K" {
		t.Fatalf("version file = %+v", file)
	}
	want := map[string]string{filepath.Base(anchorPath): "1080p", filepath.Base(uhdPath): "4K"}
	if got := versionLabels(t, st, media.ID); !equalLabels(got, want) {
		t.Fatalf("labels = %v, want %v", got, want)
	}
	streams, err := st.MediaFileStreams(ctx, file.ContentFingerprint)
	if err != nil || len(streams) != 1 {
		t.Fatalf("version streams = %v, %v", streams, err)
	}

	// A re-scan of the same bytes keeps the slot even under another label.
	req.Label = "UHD"
	if again, err := st.ImportMediaFileVersion(ctx, req); err != nil || again.VersionLabel != "4K" {
		t.Fatalf("re-scan = %+v, %v; want slot 4K kept", again, err)
	}
	if got := versionLabels(t, st, media.ID); !equalLabels(got, want) {
		t.Fatalf("labels after re-scan = %v, want %v", got, want)
	}
}

// TestImportMediaFileVersionReplacedInPlace: new bytes at a Version's path
// retire the old bytes first, so they take the slot the old bytes held.
func TestImportMediaFileVersionReplacedInPlace(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	media, anchor, err := st.ImportMediaFile(ctx, versionImport("library-local", filepath.Join(root, "Night Harbor (2004) - 1080p.mkv"), "Night Harbor"))
	if err != nil {
		t.Fatal(err)
	}
	uhdPath := filepath.Join(root, "Night Harbor (2004) - 4K.mkv")
	req := MediaVersionImport{
		MediaID:           media.ID,
		File:              versionImport("library-local", uhdPath, "Night Harbor"),
		Label:             "4K",
		AnchorFingerprint: anchor.ContentFingerprint,
		AnchorLabel:       "1080p",
	}
	if _, err := st.ImportMediaFileVersion(ctx, req); err != nil {
		t.Fatal(err)
	}
	req.File.ContentFingerprint = HashMediaFilePath(uhdPath + "#remux")
	replaced, err := st.ImportMediaFileVersion(ctx, req)
	if err != nil || replaced.VersionLabel != "4K" {
		t.Fatalf("replaced bytes = %+v, %v; want the 4K slot", replaced, err)
	}
	files, err := st.MediaFilesForMedia(ctx, media.ID, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}})
	if err != nil || len(files) != 2 {
		t.Fatalf("live files = %+v, %v; want the 1080p file and the new 4K bytes", files, err)
	}
	for _, f := range files {
		if f.Path == uhdPath && f.ContentFingerprint != req.File.ContentFingerprint {
			t.Fatalf("4K slot still serves the old bytes %q", f.ContentFingerprint)
		}
	}
}

func TestImportsRefusePathOwnedByAnotherLibrary(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"single", "Parts", "Version"} {
		t.Run(method, func(t *testing.T) {
			st := openSeeded(t)
			ctx := t.Context()
			root := t.TempDir()
			source := versionImport("library-local", filepath.Join(root, "occupied.mkv"), "Source")
			sourceMedia, sourceFile, err := st.ImportMediaFile(ctx, source)
			if err != nil {
				t.Fatal(err)
			}
			anchor := versionImport("library-archive", filepath.Join(root, "anchor.mkv"), "Destination")
			anchorMedia, _, err := st.ImportMediaFile(ctx, anchor)
			if err != nil {
				t.Fatal(err)
			}
			replacement := versionImport(anchor.LibraryID, source.Path, "Replacement")
			replacement.ContentFingerprint = HashMediaFilePath(source.Path + "#new-bytes")

			switch method {
			case "single":
				_, _, err = st.ImportMediaFile(ctx, replacement)
			case "Parts":
				_, _, err = st.ImportMediaFilePartsResettingMarkers(ctx, []ImportMediaFilePart{
					{File: anchor, SourceOrdinal: 1},
					{File: replacement, SourceOrdinal: 2},
				}, []string{"part-boundary"})
			case "Version":
				_, err = st.ImportMediaFileVersion(ctx, MediaVersionImport{
					MediaID: anchorMedia.ID, File: replacement, Label: "Alternate",
					AnchorFingerprint: anchor.ContentFingerprint, AnchorLabel: "Original",
				})
			}
			var conflict *FingerprintOwnedByOtherLibraryError
			if !errors.As(err, &conflict) || !slices.Equal(conflict.Paths, []string{source.Path}) {
				t.Errorf("import error = %v, want ownership refusal for %q", err, source.Path)
			}
			sourceFiles, err := st.MediaFilesForMedia(ctx, sourceMedia.ID, LibraryFilter{AllowedIDs: []LibraryID{source.LibraryID}})
			if err != nil || len(sourceFiles) != 1 || sourceFiles[0].Path != sourceFile.Path || sourceFiles[0].ContentFingerprint != sourceFile.ContentFingerprint {
				t.Errorf("source files = %+v, %v; want %q at %q still available", sourceFiles, err, sourceFile.ContentFingerprint, sourceFile.Path)
			}
			anchorFiles, err := st.MediaFilesForMedia(ctx, anchorMedia.ID, LibraryFilter{AllowedIDs: []LibraryID{anchor.LibraryID}, Revealed: true})
			if err != nil || len(anchorFiles) != 1 || anchorFiles[0].VersionLabel != "" || anchorFiles[0].ContentFingerprint != anchor.ContentFingerprint {
				t.Errorf("destination files = %+v, %v; want only the unchanged anchor", anchorFiles, err)
			}
			if _, found, err := st.MediaFileExistsByFingerprint(ctx, replacement.ContentFingerprint); err != nil || found {
				t.Errorf("replacement fingerprint exists = %t, %v; want false, nil", found, err)
			}
		})
	}
}

func TestImportMediaFileRefusesVersionCopiedToAnotherLibrary(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	media, anchor, err := st.ImportMediaFile(ctx, versionImport("library-local", filepath.Join(root, "Night Harbor (2004) - 1080p.mkv"), "Night Harbor"))
	if err != nil {
		t.Fatal(err)
	}
	uhd := versionImport("library-local", filepath.Join(root, "Night Harbor (2004) - 4K.mkv"), "Night Harbor")
	if _, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{
		MediaID: media.ID, File: uhd, Label: "4K",
		AnchorFingerprint: anchor.ContentFingerprint, AnchorLabel: "1080p",
	}); err != nil {
		t.Fatal(err)
	}

	copied := versionImport("library-archive", filepath.Join(root, "archive", "Night Harbor (2004) - 1080p.mkv"), "Night Harbor")
	for _, fingerprint := range []string{anchor.ContentFingerprint, uhd.ContentFingerprint} {
		copied.ContentFingerprint = fingerprint
		var conflict *FingerprintOwnedByOtherLibraryError
		if _, _, err := st.ImportMediaFile(ctx, copied); !errors.As(err, &conflict) {
			t.Fatalf("copy import error = %v, want fingerprint refusal", err)
		}
	}
	labels := versionLabels(t, st, media.ID)
	if labels[filepath.Base(anchor.Path)] != "1080p" || labels[filepath.Base(uhd.Path)] != "4K" || len(labels) != 2 {
		t.Fatalf("source Media files = %v; want both original Versions", labels)
	}
}

func TestImportMediaFileRefusesRetainedFingerprintInAnotherLibrary(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	source := versionImport("library-archive", "/archive/retained.mkv", "Retained")
	media, _, err := st.ImportMediaFile(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{AllowedIDs: []LibraryID{source.LibraryID}, Revealed: true}
	if err := st.TrashMedia(ctx, media.ID, filter); err != nil {
		t.Fatal(err)
	}
	copy := source
	copy.LibraryID, copy.Path = "library-local", "/local/copied.mkv"
	for _, missing := range []bool{false, true} {
		if missing {
			if err := st.MarkMediaFileMissing(ctx, source.LibraryID, source.Path); err != nil {
				t.Fatal(err)
			}
		}
		var conflict *FingerprintOwnedByOtherLibraryError
		if _, _, err := st.ImportMediaFile(ctx, copy); !errors.As(err, &conflict) {
			t.Fatalf("single import error for missing=%t = %v, want fingerprint refusal", missing, err)
		}
		if _, _, err := st.ImportMediaFileParts(ctx, []ImportMediaFilePart{{File: copy, SourceOrdinal: 1}}); !errors.As(err, &conflict) {
			t.Fatalf("group import error for missing=%t = %v, want fingerprint refusal", missing, err)
		}
		var owner LibraryID
		var path string
		var trashed, storedMissing bool
		err := st.catalogR.QueryRowContext(ctx, `
			SELECT m.library_id, f.path, m.trashed_at_ms IS NOT NULL, f.missing_at_ms IS NOT NULL
			FROM media_file f JOIN media m ON m.id = f.media_id
			WHERE f.content_fingerprint = ?`, source.ContentFingerprint).Scan(&owner, &path, &trashed, &storedMissing)
		if err != nil || owner != source.LibraryID || path != source.Path || !trashed || storedMissing != missing {
			t.Fatalf("retained file owner=%q path=%q trashed=%t missing=%t, err=%v", owner, path, trashed, storedMissing, err)
		}
	}
}

// TestImportMediaFileVersionUnlabelledTakesDefaultSlot: a labelled file
// imported first moves out of the default slot when an unlabelled sibling
// arrives, so the unlabelled file becomes the primary.
func TestImportMediaFileVersionUnlabelledTakesDefaultSlot(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	extendedPath := filepath.Join(root, "Coastline (1998) - Extended.mkv")
	extended := versionImport("library-local", extendedPath, "Coastline")
	extended.VideoWidthHint, extended.VideoHeightHint, extended.DurationSecondsHint = 3840, 2160, 140
	media, anchor, err := st.ImportMediaFile(ctx, extended)
	if err != nil {
		t.Fatal(err)
	}
	plainPath := filepath.Join(root, "Coastline (1998).mkv")
	plain := versionImport("library-local", plainPath, "Coastline")
	plain.Codec, plain.VideoWidthHint, plain.VideoHeightHint, plain.DurationSecondsHint = "h264", 1920, 1080, 120
	if _, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{
		MediaID:           media.ID,
		File:              plain,
		AnchorFingerprint: anchor.ContentFingerprint,
		AnchorLabel:       "Extended",
	}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{filepath.Base(extendedPath): "Extended", filepath.Base(plainPath): ""}
	if got := versionLabels(t, st, media.ID); !equalLabels(got, want) {
		t.Fatalf("labels = %v, want %v", got, want)
	}
	primary, err := st.PrimaryMediaFile(ctx, media.ID, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}})
	if err != nil || filepath.Base(primary.Path) != filepath.Base(plainPath) {
		t.Fatalf("primary = %+v, %v; want the unlabelled file", primary, err)
	}
	// The row now describes the first Version, the unlabelled file, which
	// playback judges by the row.
	row, err := st.Media(ctx, media.ID, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}})
	if err != nil {
		t.Fatal(err)
	}
	if row.Codec != "h264" || row.VideoWidth != 1920 || row.VideoHeight != 1080 || row.DurationSeconds != 120 {
		t.Fatalf("row facts = %s %dx%d %vs, want the unlabelled file's h264 1920x1080 120s", row.Codec, row.VideoWidth, row.VideoHeight, row.DurationSeconds)
	}
}

// TestMediaRowKeepsFirstVersionFacts: the row holds the first Version's probe
// facts. A plain re-import of a later Version, as a rescan's seeded anchor
// does, leaves them alone; a first Version attached without a probe keeps
// the known duration; and the first Version still names the row's facts
// after its file goes missing.
func TestMediaRowKeepsFirstVersionFacts(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}
	root := t.TempDir()
	extendedPath := filepath.Join(root, "Coastline (1998) - Extended.mkv")
	extended := versionImport("library-local", extendedPath, "Coastline")
	extended.VideoWidthHint, extended.VideoHeightHint, extended.DurationSecondsHint = 3840, 2160, 140
	media, anchor, err := st.ImportMediaFile(ctx, extended)
	if err != nil {
		t.Fatal(err)
	}
	plainPath := filepath.Join(root, "Coastline (1998).mkv")
	plain := versionImport("library-local", plainPath, "Coastline")
	plain.Codec, plain.VideoWidthHint, plain.VideoHeightHint, plain.DurationSecondsHint = "h264", 1920, 1080, 120
	if _, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{
		MediaID: media.ID, File: plain, AnchorFingerprint: anchor.ContentFingerprint, AnchorLabel: "Extended",
	}); err != nil {
		t.Fatal(err)
	}
	wantRow := func(when string) {
		t.Helper()
		row, err := st.Media(ctx, media.ID, filter)
		if err != nil {
			t.Fatal(err)
		}
		if row.Codec != "h264" || row.VideoWidth != 1920 || row.VideoHeight != 1080 || row.DurationSeconds != 120 {
			t.Fatalf("%s: row facts = %s %dx%d %vs, want the first Version's h264 1920x1080 120s", when, row.Codec, row.VideoWidth, row.VideoHeight, row.DurationSeconds)
		}
	}
	reimported, _, err := st.ImportMediaFile(ctx, extended)
	if err != nil {
		t.Fatal(err)
	}
	if reimported.ID != media.ID {
		t.Fatalf("re-import landed on %s, want %s", reimported.ID, media.ID)
	}
	if reimported.Codec != "h264" || reimported.VideoHeight != 1080 || reimported.DurationSeconds != 120 {
		t.Fatalf("re-import returned %s %dp %vs, want the stored first Version's facts", reimported.Codec, reimported.VideoHeight, reimported.DurationSeconds)
	}
	wantRow("after a plain re-import of the Extended Version")

	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media_file SET missing_at_ms = 1 WHERE content_fingerprint = ?`, plain.ContentFingerprint); err != nil {
		t.Fatal(err)
	}
	if fp, _, err := st.MediaFactsFingerprint(ctx, media.ID); err != nil || fp != plain.ContentFingerprint {
		t.Fatalf("MediaFactsFingerprint with the first file missing = %q, %v; want the missing first file %q", fp, err, plain.ContentFingerprint)
	}
	wantRow("with the first Version's file missing")
}

// TestImportMediaFileVersionWithoutProbeKeepsDuration: a first Version
// attached with no probe facts takes the slot's container and codec but does
// not erase the duration already known for the title.
func TestImportMediaFileVersionWithoutProbeKeepsDuration(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	extendedPath := filepath.Join(root, "Night Harbor (2001) - Extended.mkv")
	extended := versionImport("library-local", extendedPath, "Night Harbor")
	extended.VideoWidthHint, extended.VideoHeightHint, extended.DurationSecondsHint = 1920, 1080, 140
	media, anchor, err := st.ImportMediaFile(ctx, extended)
	if err != nil {
		t.Fatal(err)
	}
	uhdPath := filepath.Join(root, "Night Harbor (2001) - 4K.mkv")
	uhd := versionImport("library-local", uhdPath, "Night Harbor")
	if _, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{
		MediaID: media.ID, File: uhd, Label: "4K", AnchorFingerprint: anchor.ContentFingerprint, AnchorLabel: "Extended",
	}); err != nil {
		t.Fatal(err)
	}
	if fp, _, err := st.MediaFactsFingerprint(ctx, media.ID); err != nil || fp != uhd.ContentFingerprint {
		t.Fatalf("MediaFactsFingerprint = %q, %v; want the 4K file, first in label order", fp, err)
	}
	row, err := st.Media(ctx, media.ID, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}})
	if err != nil {
		t.Fatal(err)
	}
	if row.DurationSeconds != 140 || row.VideoWidth != 0 || row.VideoHeight != 0 {
		t.Fatalf("row after a probe-less first Version = %dx%d %vs, want unknown frame size and the known 140s", row.VideoWidth, row.VideoHeight, row.DurationSeconds)
	}
}

// TestImportMediaFileVersionUnprobedRefreshKeepsFrameSize: re-importing the
// first Version's own bytes without a probe keeps the frame size the row holds
// for it.
func TestImportMediaFileVersionUnprobedRefreshKeepsFrameSize(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	extended := versionImport("library-local", filepath.Join(root, "Night Harbor (2001) - Extended.mkv"), "Night Harbor")
	extended.VideoWidthHint, extended.VideoHeightHint, extended.DurationSecondsHint = 1920, 1080, 140
	media, anchor, err := st.ImportMediaFile(ctx, extended)
	if err != nil {
		t.Fatal(err)
	}
	uhd := versionImport("library-local", filepath.Join(root, "Night Harbor (2001) - 4K.mkv"), "Night Harbor")
	uhd.VideoWidthHint, uhd.VideoHeightHint, uhd.DurationSecondsHint = 3840, 2160, 141
	if _, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{
		MediaID: media.ID, File: uhd, Label: "4K", AnchorFingerprint: anchor.ContentFingerprint, AnchorLabel: "Extended",
	}); err != nil {
		t.Fatal(err)
	}
	unprobed := uhd
	unprobed.VideoWidthHint, unprobed.VideoHeightHint, unprobed.DurationSecondsHint = 0, 0, 0
	if _, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{
		MediaID: media.ID, File: unprobed, Label: "4K", AnchorFingerprint: anchor.ContentFingerprint,
	}); err != nil {
		t.Fatal(err)
	}
	row, err := st.Media(ctx, media.ID, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}})
	if err != nil {
		t.Fatal(err)
	}
	if row.VideoWidth != 3840 || row.VideoHeight != 2160 || row.DurationSeconds != 141 {
		t.Fatalf("row after an unprobed refresh of the first Version = %dx%d %vs, want 3840x2160 141s", row.VideoWidth, row.VideoHeight, row.DurationSeconds)
	}
	if _, versioned, err := st.MediaFactsFingerprint(ctx, media.ID); err != nil || !versioned {
		t.Fatalf("MediaFactsFingerprint versioned = %v, %v; want true for two Versions", versioned, err)
	}
}

// TestImportMediaFileVersionRefusesAndRollsBack: a taken slot, bytes on
// another Media, a Media in another Library or a bad label all refuse, and a
// refusal undoes the anchor relabel.
func TestImportMediaFileVersionRefusesAndRollsBack(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	firstPath := filepath.Join(root, "Night Harbor (2004).mkv")
	media, anchor, err := st.ImportMediaFile(ctx, versionImport("library-local", firstPath, "Night Harbor"))
	if err != nil {
		t.Fatal(err)
	}
	otherPath := filepath.Join(root, "Coastline (1998).mkv")
	if _, _, err := st.ImportMediaFile(ctx, versionImport("library-local", otherPath, "Coastline")); err != nil {
		t.Fatal(err)
	}

	cases := map[string]MediaVersionImport{
		// Two unlabelled files of one title: the default slot is taken. The
		// anchor relabel to "" is a no-op, so this checks the slot guard.
		"default slot taken": {MediaID: media.ID, File: versionImport("library-local", filepath.Join(root, "Night Harbor (2004) copy.mkv"), "Night Harbor")},
		// Coastline's bytes already belong to Coastline's Media.
		"bytes on another media": {MediaID: media.ID, File: versionImport("library-local", otherPath, "Coastline"), Label: "Alt",
			AnchorFingerprint: anchor.ContentFingerprint, AnchorLabel: "Theatrical"},
		"media in another library": {MediaID: media.ID, File: versionImport("library-archive", filepath.Join(root, "Night Harbor (2004) - 4K.mkv"), "Night Harbor"), Label: "4K"},
		"unknown media":            {MediaID: "media-absent", File: versionImport("library-local", filepath.Join(root, "x.mkv"), "x"), Label: "4K"},
	}
	for name, req := range cases {
		if _, err := st.ImportMediaFileVersion(ctx, req); !errors.Is(err, ErrVersionNotAttached) {
			t.Errorf("%s: err = %v, want ErrVersionNotAttached", name, err)
		}
	}
	if got := versionLabels(t, st, media.ID); !equalLabels(got, map[string]string{filepath.Base(firstPath): ""}) {
		t.Fatalf("refused attaches changed the Media: %v", got)
	}

	for _, label := range []string{" 4K", "a\tb", strings.Repeat("x", MaxMediaVersionLabelLen+1)} {
		_, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{MediaID: media.ID, File: versionImport("library-local", filepath.Join(root, "y.mkv"), "y"), Label: label})
		if err == nil || errors.Is(err, ErrVersionNotAttached) {
			t.Errorf("label %q: err = %v, want a validation error", label, err)
		}
	}
}

func equalLabels(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			return false
		}
	}
	return true
}

// TestMediaFilesInDirectoryListsOnlyDirectChildren: files in a subdirectory or
// in a directory whose name extends this one are left out.
func TestMediaFilesInDirectoryListsOnlyDirectChildren(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	dir := filepath.Join(root, "Night Harbor (2004)")
	for _, path := range []string{
		filepath.Join(dir, "Night Harbor (2004) - 4K.mkv"),
		filepath.Join(dir, "extras", "Night Harbor (2004) - Trailer.mkv"),
		filepath.Join(root, "Night Harbor (2004)2", "Night Harbor (2004).mkv"),
		filepath.Join(root, "Night Harbor (2004)-copy", "Night Harbor (2004).mkv"),
	} {
		if _, _, err := st.ImportMediaFile(ctx, versionImport("library-local", path, "Night Harbor")); err != nil {
			t.Fatal(err)
		}
	}
	files, err := st.MediaFilesInDirectory(ctx, "library-local", dir)
	if err != nil || len(files) != 1 || filepath.Base(files[0].Path) != "Night Harbor (2004) - 4K.mkv" {
		t.Fatalf("files = %+v, %v; want only the 4K file", files, err)
	}
}

// TestMediaFilesForMediaReturnsCatalogSize pins CORE-1844: every Version's
// recorded size_bytes reaches MediaFilesForMedia callers, and a file scanned
// before its size was recorded reads as 0.
func TestMediaFilesForMediaReturnsCatalogSize(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	anchorReq := versionImport("library-local", filepath.Join(root, "Harbor Lights - 1080p.mkv"), "Harbor Lights")
	anchorReq.SizeBytes = 4096
	media, anchor, err := st.ImportMediaFile(ctx, anchorReq)
	if err != nil {
		t.Fatal(err)
	}
	uhdPath := filepath.Join(root, "Harbor Lights - 4K.mkv")
	uhd := versionImport("library-local", uhdPath, "Harbor Lights")
	uhd.SizeBytes = 8192
	if _, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{
		MediaID: media.ID, File: uhd, Label: "4K",
		AnchorFingerprint: anchor.ContentFingerprint, AnchorLabel: "1080p",
	}); err != nil {
		t.Fatal(err)
	}
	unsizedPath := filepath.Join(root, "Harbor Lights - 720p.mkv")
	if _, err := st.ImportMediaFileVersion(ctx, MediaVersionImport{
		MediaID: media.ID, File: versionImport("library-local", unsizedPath, "Harbor Lights"), Label: "720p",
	}); err != nil {
		t.Fatal(err)
	}
	files, err := st.MediaFilesForMedia(ctx, media.ID, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int64{anchorReq.Path: 4096, uhdPath: 8192, unsizedPath: 0}
	if len(files) != len(want) {
		t.Fatalf("files = %+v, want %d", files, len(want))
	}
	for _, f := range files {
		if size, ok := want[f.Path]; !ok || f.SizeBytes != size {
			t.Fatalf("%s size = %d, want %d", f.Path, f.SizeBytes, size)
		}
	}
}
