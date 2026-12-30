package store

import (
	"context"
	"errors"
	"testing"
)

// CORE-3103: managed sidecars live with their owning Library, survive a scan's
// full replace, and on an Encrypted Library never reach catalog.db.

func TestManagedSidecarCaptionsAreLibraryOwnedAndSurviveRescan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	libraryID := LibraryID("library-local")
	imported := encryptedImport(libraryID, "sha256:managed-plain", "/plain/Managed.mkv")
	imported.Sidecars = []MediaFileSidecarCaption{{RelPath: "Managed.en.srt", Kind: SidecarKindCaption, Format: "srt", Language: "en"}}
	media, _, err := st.ImportMediaFile(ctx, imported)
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	fp := imported.ContentFingerprint
	managed := MediaFileSidecarCaption{RelPath: ManagedSidecarPrefix + "0123abcd.srt", Format: "srt", Language: "fr", SDH: true}
	if err := st.AddManagedSidecarCaption(ctx, libraryID, fp, managed); err != nil {
		t.Fatalf("AddManagedSidecarCaption: %v", err)
	}
	other, err := st.CreateLibrary(ctx, "Other 3103", false, "", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	foreign := MediaFileSidecarCaption{RelPath: ManagedSidecarPrefix + "ffff.srt", Format: "srt", Language: "de"}
	if err := st.AddManagedSidecarCaption(ctx, other.ID, fp, foreign); err != nil {
		t.Fatalf("AddManagedSidecarCaption other: %v", err)
	}

	got, err := st.MediaFileSidecarCaptions(ctx, media.ID, fp)
	if err != nil {
		t.Fatalf("MediaFileSidecarCaptions: %v", err)
	}
	if len(got) != 2 || got[0].RelPath != "Managed.en.srt" || got[0].Managed() ||
		got[1].RelPath != managed.RelPath || got[1].ManagedLibraryID != libraryID || got[1].Language != "fr" || !got[1].SDH || got[1].Kind != SidecarKindCaption {
		t.Fatalf("sidecars = %+v, want the scanned one then this Library's managed one", got)
	}
	if scanned, err := st.MediaFileSidecarCaptions(ctx, "", fp); err != nil || len(scanned) != 1 || scanned[0].Managed() {
		t.Fatalf("fingerprint-only read = %+v, %v, want the scanned sidecar alone", scanned, err)
	}

	// A rescan replaces the scanned sidecars and keeps the managed ones.
	imported.Sidecars = []MediaFileSidecarCaption{{RelPath: "Managed.es.srt", Kind: SidecarKindCaption, Format: "srt", Language: "es"}}
	if _, _, err := st.ImportMediaFile(ctx, imported); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	got, err = st.MediaFileSidecarCaptions(ctx, media.ID, fp)
	if err != nil || len(got) != 2 || got[0].RelPath != "Managed.es.srt" || got[1].RelPath != managed.RelPath {
		t.Fatalf("after rescan = %+v, %v", got, err)
	}

	// Removal matches only this Library's managed row.
	if ok, err := st.RemoveManagedSidecarCaption(ctx, libraryID, fp, "Managed.es.srt"); err != nil || ok {
		t.Fatalf("remove scanned = %v, %v, want false", ok, err)
	}
	if ok, err := st.RemoveManagedSidecarCaption(ctx, libraryID, fp, foreign.RelPath); err != nil || ok {
		t.Fatalf("remove foreign = %v, %v, want false", ok, err)
	}
	if names, err := st.ManagedSidecarNames(ctx, libraryID); err != nil || len(names) != 1 || names[0] != "0123abcd.srt" {
		t.Fatalf("ManagedSidecarNames = %v, %v", names, err)
	}
	if ok, err := st.RemoveManagedSidecarCaption(ctx, libraryID, fp, managed.RelPath); err != nil || !ok {
		t.Fatalf("remove managed = %v, %v, want true", ok, err)
	}
	if got, err := st.MediaFileSidecarCaptions(ctx, media.ID, fp); err != nil || len(got) != 1 {
		t.Fatalf("after remove = %+v, %v", got, err)
	}
}

func TestAddManagedSidecarCaptionValidatesPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	for _, rel := range []string{"", "clip.srt", "managed/", "managed/../x.srt", "managed/a/b.srt", `managed/a\b.srt`, "managed/.."} {
		err := st.AddManagedSidecarCaption(ctx, "library-local", "fp", MediaFileSidecarCaption{RelPath: rel, Format: "srt"})
		var verr ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("rel %q: err = %v, want ValidationError", rel, err)
		}
	}
}

func TestManagedSidecarCaptionOfEncryptedLibraryStaysOnItsPlane(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "Private Subtitle Film")
	defer st.Close()
	libraryID := media.LibraryID
	files, err := st.MediaFilesForMedia(ctx, media.ID, LibraryFilter{AllLibraries: true})
	if err != nil || len(files) == 0 {
		t.Fatalf("MediaFilesForMedia = %v, %v", files, err)
	}
	fp := files[0].ContentFingerprint
	caption := MediaFileSidecarCaption{RelPath: ManagedSidecarPrefix + "beef.srt", Format: "srt", Language: "ja"}
	if err := st.AddManagedSidecarCaption(ctx, libraryID, fp, caption); err != nil {
		t.Fatalf("AddManagedSidecarCaption: %v", err)
	}
	got, err := st.MediaFileSidecarCaptions(ctx, media.ID, fp)
	if err != nil || len(got) != 1 || got[0].RelPath != caption.RelPath || got[0].ManagedLibraryID != libraryID {
		t.Fatalf("encrypted sidecars = %+v, %v", got, err)
	}
	var leaked int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_file_sidecar_caption WHERE content_fingerprint = ? OR managed_library_id = ?`, fp, libraryID).Scan(&leaked); err != nil {
		t.Fatalf("count catalog rows: %v", err)
	}
	if leaked != 0 {
		t.Fatalf("catalog.db holds %d sidecar rows of the Encrypted Library", leaked)
	}

	if err := st.SealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatalf("SealEncryptedLibraryDB: %v", err)
	}
	if err := st.AddManagedSidecarCaption(ctx, libraryID, fp, caption); !errors.Is(err, ErrEncryptedLibraryDBDisabled) {
		t.Fatalf("sealed add err = %v, want ErrEncryptedLibraryDBDisabled", err)
	}
	if got, err := st.MediaFileSidecarCaptions(ctx, media.ID, fp); err != nil || len(got) != 0 {
		t.Fatalf("sealed read = %+v, %v, want nothing", got, err)
	}
}

// A Library that became Encrypted keeps the managed rows it recorded while
// plaintext in catalog.db; they still name members sealed in place, so the
// orphan sweep must count them beside the plane's own (CORE-4480).
func TestManagedSidecarNamesIncludeLegacyCatalogRowsOfEncryptedLibrary(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "Converted Subtitle Film")
	defer st.Close()
	libraryID := media.LibraryID
	files, err := st.MediaFilesForMedia(ctx, media.ID, LibraryFilter{AllLibraries: true})
	if err != nil || len(files) == 0 {
		t.Fatalf("MediaFilesForMedia = %v, %v", files, err)
	}
	fp := files[0].ContentFingerprint
	if err := st.AddManagedSidecarCaption(ctx, libraryID, fp, MediaFileSidecarCaption{RelPath: ManagedSidecarPrefix + "plane.srt", Format: "srt"}); err != nil {
		t.Fatal(err)
	}
	// The legacy row's file stays in catalog.db in production; the seeded
	// Media here lives on the plane, so the foreign key is lifted on one
	// connection for the insert.
	conn, err := st.catalogW.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO media_file_sidecar_caption(content_fingerprint, rel_path, kind, format, language, is_forced, is_sdh, managed_library_id)
		VALUES (?, ?, 'caption', 'srt', '', 0, 0, ?)`, fp, ManagedSidecarPrefix+"legacy.srt", libraryID); err != nil {
		t.Fatal(err)
	}
	names, err := st.ManagedSidecarNames(ctx, libraryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || names[0] != "plane.srt" || names[1] != "legacy.srt" {
		t.Fatalf("names = %v, want the plane row then the legacy catalog row", names)
	}
}
