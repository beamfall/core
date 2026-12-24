package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

func TestFileUnitResolveCompanionsAndSkipsSymlinksAndCataloged(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "Film")
	primary := filepath.Join(dir, "Solaris.mp4")
	importFileOnDisk(t, st, "library-local", primary, "Solaris", "oshash-solaris-1")

	// Another cataloged media file sharing the stem (e.g. an alternate cut/file
	// that happens to have a sidecar-like name) must NEVER be returned as a companion.
	otherCataloged := filepath.Join(dir, "Solaris.vtt")
	importFileOnDisk(t, st, "library-local", otherCataloged, "Solaris Track", "oshash-solaris-2")

	// Real companion sidecars across all match modes.
	files := []string{
		"Solaris.en.forced.srt", // Core base caption (stem-dot)
		"Solaris.funscript",     // Bundle.InteractiveSidecars (stem-dot)
		"Solaris.nfo",           // spec stem-exact
		"Solaris-poster.jpg",    // spec stem-suffix
		"Solaris.cdg",           // spec stem-exact
		"unrelated.srt",         // unrelated stem -> ignored
	}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Symlink companion must be skipped.
	outside := filepath.Join(t.TempDir(), "secret.srt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "Solaris.fr.srt")); err != nil {
		t.Fatal(err)
	}

	// .beamfall-trash must be skipped.
	if err := os.MkdirAll(filepath.Join(dir, managedFileTrashDir), 0o700); err != nil {
		t.Fatal(err)
	}

	spec := &sdk.FileManagementSpec{
		StorageBacked:  true,
		FolderUnitMode: "none",
		CompanionSidecars: []sdk.CompanionSidecarSpec{
			{Kind: "metadata", MatchMode: "stem-exact", Extensions: []string{".nfo"}, RenameWithMedia: true},
			{Kind: "artwork", MatchMode: "stem-suffix", Suffixes: []string{"-poster"}, Extensions: []string{".jpg"}, RenameWithMedia: true},
			{Kind: "auxiliary", MatchMode: "stem-exact", Extensions: []string{".cdg"}, RenameWithMedia: true},
		},
	}

	unit, err := st.ResolveFileUnit(ctx, "library-local", primary, spec, "funscript")
	if err != nil {
		t.Fatalf("ResolveFileUnit: %v", err)
	}

	got := map[string]FileUnitCompanion{}
	for _, c := range unit.Companions {
		got[c.RelPath] = c
	}

	wantNames := []string{"Solaris.en.forced.srt", "Solaris.funscript", "Solaris.nfo", "Solaris-poster.jpg", "Solaris.cdg"}
	if len(got) != len(wantNames) {
		t.Fatalf("companions = %v, want %v", got, wantNames)
	}
	for _, name := range wantNames {
		if _, ok := got[name]; !ok {
			t.Fatalf("missing expected companion %q in %v", name, got)
		}
	}
	if _, ok := got["Solaris.fr.srt"]; ok {
		t.Fatal("symlink Solaris.fr.srt should have been skipped")
	}
	if _, ok := got["Solaris.vtt"]; ok {
		t.Fatal("cataloged media file Solaris.vtt should have been skipped")
	}
	if got["Solaris.en.forced.srt"].StemSuffix != ".en.forced.srt" {
		t.Fatalf("StemSuffix = %q, want .en.forced.srt", got["Solaris.en.forced.srt"].StemSuffix)
	}
	if got["Solaris-poster.jpg"].StemSuffix != "-poster.jpg" {
		t.Fatalf("StemSuffix = %q, want -poster.jpg", got["Solaris-poster.jpg"].StemSuffix)
	}
}

func TestFileUnitDedicatedDirectoryMoveTrashAndScope(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1700260000, 0)
	filter := LibraryFilter{AllLibraries: true}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dest, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	profiles, err := st.Profiles(ctx)
	if err != nil || len(profiles) == 0 {
		t.Fatalf("profiles: %v", err)
	}
	lib, err := st.CreateLibrary(ctx, "Destination", false, "", profiles[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	for id, path := range map[LibraryID]string{"library-local": root, lib.ID: dest} {
		if err := st.SetLibraryRoots(ctx, id, []string{path}); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "Dedicated")
	file := filepath.Join(dir, "Main.mp4")
	importFileOnDisk(t, st, "library-local", file, "Main", "dedicated")
	if err := os.WriteFile(filepath.Join(dir, "poster.jpg"), []byte("poster"), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := &sdk.FileManagementSpec{StorageBacked: true, FolderUnitMode: "dedicated-media-dir",
		CompanionSidecars: []sdk.CompanionSidecarSpec{{Kind: "artwork", MatchMode: "folder-fixed", FixedNames: []string{"poster.jpg"}}}}
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanMove, Paths: []string{file}, DestinationLibrary: lib.ID, DestinationFolder: dest}
	run := func(want string) string {
		t.Helper()
		plan, err := st.FilePlanPreview(ctx, req, spec, filter)
		if err != nil || len(plan.Actions) != 1 || plan.Actions[0].SourcePath != want {
			t.Fatalf("expected source %q, got %+v %v", want, plan, err)
		}
		req.ExpectedPlanHash = plan.PlanHash
		batch, _, err := st.FilePlanApply(ctx, req, spec, filter, now)
		if err != nil {
			t.Fatal(err)
		}
		return batch.ID
	}
	batch := run(dir)
	if _, err := st.UndoBatch(ctx, batch, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}, now); err == nil {
		t.Fatal("allowed directory undo from hidden destination")
	}
	assertFileContent(t, filepath.Join(dest, "Dedicated", "poster.jpg"), "poster")
	if _, err := st.UndoBatch(ctx, batch, filter, now); err != nil {
		t.Fatal(err)
	}
	req = FilePlanRequest{LibraryID: "library-local", Kind: FilePlanTrash, Paths: []string{file}}
	batch = run(dir)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory not trashed: %v", err)
	}
	if _, err := st.UndoBatch(ctx, batch, filter, now); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, filepath.Join(dir, "poster.jpg"), "poster")
	unrelated := filepath.Join(dir, "notes.private")
	if err := os.WriteFile(unrelated, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	batch = run(file)
	assertFileContent(t, unrelated, "keep")
	if _, err := st.UndoBatch(ctx, batch, filter, now); err != nil {
		t.Fatal(err)
	}
	assertFileContent(t, file, "Main bytes")
}

func TestFileUnitFolderUnitModeDegradesOnSharedFolder(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "Dedicated")
	movieA := filepath.Join(dir, "MovieA.mp4")
	importFileOnDisk(t, st, "library-local", movieA, "Movie A", "oshash-a")
	if err := os.WriteFile(filepath.Join(dir, "poster.jpg"), []byte("poster"), 0o600); err != nil {
		t.Fatal(err)
	}

	spec := &sdk.FileManagementSpec{
		StorageBacked:  true,
		FolderUnitMode: "dedicated-media-dir",
		CompanionSidecars: []sdk.CompanionSidecarSpec{
			{Kind: "artwork", MatchMode: "folder-fixed", FixedNames: []string{"poster.jpg"}},
		},
	}

	// Single media in folder -> stays dedicated-media-dir and includes folder-fixed poster.jpg.
	unit, err := st.ResolveFileUnit(ctx, "library-local", movieA, spec)
	if err != nil {
		t.Fatalf("ResolveFileUnit(single): %v", err)
	}
	if unit.FolderUnitMode != "dedicated-media-dir" || unit.FolderUnitDegraded {
		t.Fatalf("FolderUnitMode = %q degraded=%v, want dedicated-media-dir degraded=false", unit.FolderUnitMode, unit.FolderUnitDegraded)
	}
	if len(unit.Companions) != 1 || unit.Companions[0].RelPath != "poster.jpg" {
		t.Fatalf("companions(single) = %+v, want [poster.jpg]", unit.Companions)
	}

	// Add a second distinct Media in the same folder -> degrades safely to "none" and omits folder-fixed.
	movieB := filepath.Join(dir, "MovieB.mp4")
	importFileOnDisk(t, st, "library-local", movieB, "Movie B", "oshash-b")

	unitShared, err := st.ResolveFileUnit(ctx, "library-local", movieA, spec)
	if err != nil {
		t.Fatalf("ResolveFileUnit(shared): %v", err)
	}
	if unitShared.FolderUnitMode != "none" || !unitShared.FolderUnitDegraded {
		t.Fatalf("FolderUnitMode = %q degraded=%v, want none degraded=true", unitShared.FolderUnitMode, unitShared.FolderUnitDegraded)
	}
	if len(unitShared.Companions) != 0 {
		t.Fatalf("companions(shared) = %+v, want none", unitShared.Companions)
	}

	// container-dir mode stays container-dir.
	specContainer := &sdk.FileManagementSpec{StorageBacked: true, FolderUnitMode: "container-dir"}
	unitCont, err := st.ResolveFileUnit(ctx, "library-local", movieA, specContainer)
	if err != nil {
		t.Fatalf("ResolveFileUnit(container-dir): %v", err)
	}
	if unitCont.FolderUnitMode != "container-dir" {
		t.Fatalf("FolderUnitMode = %q, want container-dir", unitCont.FolderUnitMode)
	}
}

func TestFileUnitWiredIntoRenameMoveBatchRenameDeleteRestoreAndCaptionRelPath(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1700100000, 0).UTC()
	filter := LibraryFilter{AllLibraries: true}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}

	st.SetFileManagementResolver(func(string) FileManagementPlugin {
		return FileManagementPlugin{Spec: &sdk.FileManagementSpec{
			StorageBacked: true,
			CompanionSidecars: []sdk.CompanionSidecarSpec{
				{Kind: "artwork", MatchMode: "stem-suffix", Suffixes: []string{"-poster"}, Extensions: []string{".jpg"}, RenameWithMedia: true},
			},
		}, InteractiveSidecars: []string{"funscript"}}
	})

	srcDir := filepath.Join(root, "Source")
	dstDir := filepath.Join(root, "Dest")
	if err := os.MkdirAll(dstDir, 0o750); err != nil {
		t.Fatal(err)
	}

	origMedia := filepath.Join(srcDir, "Alpha.mp4")
	importFileOnDisk(t, st, "library-local", origMedia, "Alpha", "oshash-alpha-unit")
	fp := HashMediaFilePath(origMedia)

	origSRT := filepath.Join(srcDir, "Alpha.en.srt")
	origFun := filepath.Join(srcDir, "Alpha.funscript")
	origPoster := filepath.Join(srcDir, "Alpha-poster.jpg")
	for _, p := range []string{origSRT, origFun, origPoster} {
		if err := os.WriteFile(p, []byte(filepath.Base(p)), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Insert a catalog media_file_sidecar_caption row for Alpha.en.srt.
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO media_file_sidecar_caption(content_fingerprint, rel_path, format, language)
		VALUES (?, 'Alpha.en.srt', 'srt', 'en')
	`, fp); err != nil {
		t.Fatal(err)
	}

	// 1. RenameManagedPath renames companions and updates media_file_sidecar_caption.rel_path.
	renamed, err := st.RenameManagedPath(ctx, "library-local", origMedia, "Beta.mp4", filter)
	if err != nil {
		t.Fatalf("RenameManagedPath: %v", err)
	}
	for _, p := range []string{
		filepath.Join(srcDir, "Beta.en.srt"),
		filepath.Join(srcDir, "Beta.funscript"),
		filepath.Join(srcDir, "Beta-poster.jpg"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected renamed companion %q: %v", p, err)
		}
	}
	var gotRel string
	if err := st.catalogR.QueryRowContext(ctx, `SELECT rel_path FROM media_file_sidecar_caption WHERE content_fingerprint = ?`, fp).Scan(&gotRel); err != nil {
		t.Fatal(err)
	}
	if gotRel != "Beta.en.srt" {
		t.Fatalf("sidecar rel_path after rename = %q, want Beta.en.srt", gotRel)
	}

	// 2. MoveManagedPath moves companions alongside the media file.
	moved, err := st.MoveManagedPath(ctx, "library-local", renamed.Path, dstDir, filter)
	if err != nil {
		t.Fatalf("MoveManagedPath: %v", err)
	}
	for _, name := range []string{"Beta.en.srt", "Beta.funscript", "Beta-poster.jpg"} {
		if _, err := os.Stat(filepath.Join(dstDir, name)); err != nil {
			t.Fatalf("expected moved companion %q: %v", name, err)
		}
	}

	// 3. BatchRenameManagedPaths + UndoBatch moves and restores companions and rel_path.
	batch, err := st.BatchRenameManagedPaths(ctx, "library-local", []ManagedPathRename{
		{Path: moved.Path, Name: "Gamma.mp4"},
	}, filter, now)
	if err != nil {
		t.Fatalf("BatchRenameManagedPaths: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "Gamma.en.srt")); err != nil {
		t.Fatalf("expected Gamma.en.srt after batch rename: %v", err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT rel_path FROM media_file_sidecar_caption WHERE content_fingerprint = ?`, fp).Scan(&gotRel); err != nil {
		t.Fatal(err)
	}
	if gotRel != "Gamma.en.srt" {
		t.Fatalf("sidecar rel_path after batch rename = %q, want Gamma.en.srt", gotRel)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, filter, now.Add(time.Minute)); err != nil {
		t.Fatalf("UndoBatch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "Beta.en.srt")); err != nil {
		t.Fatalf("expected Beta.en.srt restored after undo: %v", err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT rel_path FROM media_file_sidecar_caption WHERE content_fingerprint = ?`, fp).Scan(&gotRel); err != nil {
		t.Fatal(err)
	}
	if gotRel != "Beta.en.srt" {
		t.Fatalf("sidecar rel_path after undo = %q, want Beta.en.srt", gotRel)
	}

	// 4. DeleteManagedPath + RestoreManagedPath trashes and restores companions.
	trashed, err := st.DeleteManagedPath(ctx, "library-local", moved.Path, filter, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("DeleteManagedPath: %v", err)
	}
	for _, name := range []string{"Beta.mp4", "Beta.en.srt", "Beta.funscript", "Beta-poster.jpg"} {
		if _, err := os.Stat(filepath.Join(dstDir, name)); !os.IsNotExist(err) {
			t.Fatalf("expected %q to be trashed, stat err=%v", name, err)
		}
	}
	if _, err := st.RestoreManagedPath(ctx, "library-local", trashed.TrashID, filter, now.Add(3*time.Minute)); err != nil {
		t.Fatalf("RestoreManagedPath: %v", err)
	}
	for _, name := range []string{"Beta.mp4", "Beta.en.srt", "Beta.funscript", "Beta-poster.jpg"} {
		if _, err := os.Stat(filepath.Join(dstDir, name)); err != nil {
			t.Fatalf("expected %q restored: %v", name, err)
		}
	}
}
