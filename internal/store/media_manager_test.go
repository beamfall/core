package store_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestMediaManagerFolderTreeWithCountsAndTraversalGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}

	moviesDir := filepath.Join(root, "Films", "Inception (2010)")
	if err := os.MkdirAll(moviesDir, 0o750); err != nil {
		t.Fatal(err)
	}
	filmPath := filepath.Join(moviesDir, "Inception (2010).mkv")
	if err := os.WriteFile(filmPath, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	film, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: filmPath, Title: "Inception",
		Container: "mkv", Codec: "h264", Class: store.MediaClassVideo,
		ContentFingerprint: "fp-inception", Year: 2010,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Mark film as matched so only unmatched item counts as unmatched.
	if err := st.UpdateMediaMetadata(ctx, film.ID, store.MediaMetadata{
		Source: store.MutationSourceManual,
		Title:  new("Inception"),
	}); err != nil {
		t.Fatal(err)
	}

	unmatchedDir := filepath.Join(root, "Inbox")
	if err := os.MkdirAll(unmatchedDir, 0o750); err != nil {
		t.Fatal(err)
	}
	unmatchedPath := filepath.Join(unmatchedDir, "mystery.mkv")
	if err := os.WriteFile(unmatchedPath, []byte("mystery"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: unmatchedPath, Title: "mystery",
		Container: "mkv", Codec: "h264", Class: store.MediaClassVideo,
		ContentFingerprint: "fp-mystery",
	}); err != nil {
		t.Fatal(err)
	}

	tree, err := st.MediaManagerFolderTree(ctx, "library-local", "", 4, filter)
	if err != nil {
		t.Fatalf("MediaManagerFolderTree: %v", err)
	}
	if tree.ItemCount != 2 || tree.UnmatchedCount != 1 {
		t.Fatalf("root counts = items:%d unmatched:%d, want 2 and 1", tree.ItemCount, tree.UnmatchedCount)
	}
	if len(tree.Children) != 1 || len(tree.Children[0].Children) != 2 {
		t.Fatalf("unexpected tree shape: %+v", tree)
	}

	// Path traversal & symlink escape outside root must fail closed.
	outside := t.TempDir()
	escapeLink := filepath.Join(root, "escape-link")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		filepath.Join(root, ".."),
		outside,
		escapeLink,
	} {
		if _, err := st.MediaManagerFolderTree(ctx, "library-local", bad, 2, filter); err == nil {
			t.Fatalf("expected error for escaping folder %q", bad)
		}
	}
}

func TestMediaManagerItemsFilters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}

	dirA := filepath.Join(root, "A")
	dirB := filepath.Join(root, "B")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	pA := filepath.Join(dirA, "Alpha.mkv")
	pB := filepath.Join(dirB, "Beta.mkv")
	for _, p := range []string{pA, pB} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mA, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: pA, Title: "Alpha",
		Container: "mkv", Codec: "h264", Class: store.MediaClassVideo,
		ContentFingerprint: "fp-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	mB, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: pB, Title: "Beta",
		Container: "mkv", Codec: "h264", Class: store.MediaClassVideo,
		ContentFingerprint: "fp-b",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateMediaMetadata(ctx, mA.ID, store.MediaMetadata{Source: store.MutationSourceManual, Title: new("Alpha")}); err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(ctx, mB.ID, filter); err != nil {
		t.Fatal(err)
	}

	all, err := st.MediaManagerItems(ctx, filter, store.MediaManagerItemQuery{LibraryID: "library-local", FolderPath: root, IncludeSubfolders: true, Filter: "all"})
	if err != nil || all.Total != 1 || all.Items[0].ID != mA.ID {
		t.Fatalf("all = %+v, %v", all, err)
	}
	scoped, err := st.MediaManagerItems(ctx, filter, store.MediaManagerItemQuery{LibraryID: "library-local", FolderPath: dirA, Filter: "all"})
	if err != nil || scoped.Total != 1 || scoped.Items[0].ID != mA.ID {
		t.Fatalf("scoped = %+v, %v", scoped, err)
	}
	trashed, err := st.MediaManagerItems(ctx, filter, store.MediaManagerItemQuery{LibraryID: "library-local", Filter: "trash"})
	if err != nil || trashed.Total != 1 || trashed.Items[0].ID != mB.ID {
		t.Fatalf("trash = %+v, %v", trashed, err)
	}
}

func TestDiscoverCompanionSidecarsAndMoveAcrossFoldersAndLibraries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	rootA, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rootB, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{rootA}); err != nil {
		t.Fatal(err)
	}
	libB, err := st.CreateLibrary(ctx, "Archive B", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, libB.ID, []string{rootB}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}

	srcDir := filepath.Join(rootA, "Staging")
	dstFolderSame := filepath.Join(rootA, "Organized")
	dstFolderOther := filepath.Join(rootB, "Moved")
	for _, d := range []string{srcDir, dstFolderSame, dstFolderOther} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	mediaPath := filepath.Join(srcDir, "Solaris (1972).mkv")
	companionNames := []string{
		"Solaris (1972).en.srt",
		"Solaris (1972).fr.vtt",
		"Solaris (1972).ass",
		"Solaris (1972).nfo",
		"Solaris (1972)-poster.jpg",
		"Solaris (1972)-fanart.png",
	}
	unrelated := filepath.Join(srcDir, "Other Film.en.srt")
	for _, p := range append([]string{mediaPath, unrelated}, func() []string {
		out := make([]string, len(companionNames))
		for i, n := range companionNames {
			out[i] = filepath.Join(srcDir, n)
		}
		return out
	}()...) {
		if err := os.WriteFile(p, []byte("data:"+filepath.Base(p)), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: mediaPath, Title: "Solaris",
		Container: "mkv", Codec: "h264", Class: store.MediaClassVideo,
		ContentFingerprint: "fp-solaris", ModTime: time.Unix(1700000000, 0).UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}

	discovered, err := store.DiscoverCompanionSidecars(mediaPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(discovered) != len(companionNames) {
		t.Fatalf("discovered %d sidecars (%v), want %d", len(discovered), discovered, len(companionNames))
	}

	// Dry-run preview must not touch disk.
	plan, err := st.PreviewManagedMediaMove(ctx, "library-local", []string{mediaPath}, "library-local", dstFolderSame, filter)
	if err != nil {
		t.Fatalf("PreviewManagedMediaMove: %v", err)
	}
	if plan.HasConflicts || plan.SidecarCount != len(companionNames) || len(plan.Items) != 1+len(companionNames) {
		t.Fatalf("unexpected plan = %+v", plan)
	}
	if _, err := os.Lstat(mediaPath); err != nil {
		t.Fatal("dry-run moved file unexpectedly")
	}

	// Execute move within same library.
	now := time.Now().UTC()
	res, err := st.ExecuteManagedMediaMove(ctx, "library-local", []string{mediaPath}, "library-local", dstFolderSame, filter, now)
	if err != nil {
		t.Fatalf("ExecuteManagedMediaMove same lib: %v", err)
	}
	if res.MovedCount != 1+len(companionNames) || res.SidecarCount != len(companionNames) {
		t.Fatalf("unexpected result = %+v", res)
	}
	movedMediaPath := filepath.Join(dstFolderSame, "Solaris (1972).mkv")
	if _, err := os.Lstat(movedMediaPath); err != nil {
		t.Fatalf("moved media missing: %v", err)
	}
	for _, n := range companionNames {
		if _, err := os.Lstat(filepath.Join(dstFolderSame, n)); err != nil {
			t.Fatalf("companion sidecar %q did not move: %v", n, err)
		}
	}
	if _, err := os.Lstat(unrelated); err != nil {
		t.Fatalf("unrelated file should remain behind: %v", err)
	}

	// Move across libraries and verify media.library_id updates.
	if _, err := st.ExecuteManagedMediaMove(ctx, "library-local", []string{movedMediaPath}, libB.ID, dstFolderOther, filter, now); err != nil {
		t.Fatalf("ExecuteManagedMediaMove cross lib: %v", err)
	}
	updated, err := st.Media(ctx, media.ID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if updated.LibraryID != libB.ID {
		t.Fatalf("media libraryID = %q, want %q", updated.LibraryID, libB.ID)
	}
	finalMediaPath := filepath.Join(dstFolderOther, "Solaris (1972).mkv")
	if stored, err := st.MediaFileFingerprintByPath(ctx, finalMediaPath); err != nil || !stored.OK || !stored.ModTime.IsZero() {
		t.Fatalf("moved file catalog lookup = %+v, %v (want OK and cleared mtime)", stored, err)
	}

	// Conflict detection refuses overwrite and leaves source untouched.
	if err := os.WriteFile(filepath.Join(dstFolderSame, "Solaris (1972).mkv"), []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	conflictPlan, err := st.PreviewManagedMediaMove(ctx, libB.ID, []string{finalMediaPath}, "library-local", dstFolderSame, filter)
	if err != nil || !conflictPlan.HasConflicts {
		t.Fatalf("expected conflict plan, got %+v, %v", conflictPlan, err)
	}
	if _, err := st.ExecuteManagedMediaMove(ctx, libB.ID, []string{finalMediaPath}, "library-local", dstFolderSame, filter, now); err == nil {
		t.Fatal("expected move refusal on conflict")
	}
	if _, err := os.Lstat(finalMediaPath); err != nil {
		t.Fatalf("source should remain intact after conflict refusal: %v", err)
	}

	// Path traversal guard: destination outside library roots fails closed.
	outside := t.TempDir()
	if _, err := st.PreviewManagedMediaMove(ctx, libB.ID, []string{finalMediaPath}, "library-local", outside, filter); err == nil {
		t.Fatal("expected refusal for destination outside library roots")
	}
	if _, err := st.PreviewManagedMediaMove(ctx, libB.ID, []string{filepath.Join(rootB, "..")}, "library-local", dstFolderSame, filter); err == nil {
		t.Fatal("expected refusal for source path traversal")
	}
}

func TestFolderMetadataAndCoverOverrideAndRenameMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	folder := filepath.Join(root, "Collections", "Favorites")
	if err := os.MkdirAll(folder, 0o750); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	meta, err := st.SetFolderMetadata(ctx, "library-local", folder, store.FolderMetadataPatch{
		Title:      new("Curated Favorites"),
		SortTitle:  new("Favorites"),
		Summary:    new("Hand-picked reels"),
		Year:       new(2024),
		Tags:       &[]string{"4K", "HDR"},
		FieldLocks: &[]string{"title", "summary"},
	}, filter, now)
	if err != nil {
		t.Fatalf("SetFolderMetadata: %v", err)
	}
	if meta.Title != "Curated Favorites" || meta.Year != 2024 || !slices.Equal(meta.Tags, []string{"4K", "HDR"}) {
		t.Fatalf("unexpected folder metadata: %+v", meta)
	}

	coverBytes := []byte("fake-png-bytes")
	withCover, err := st.SetFolderCoverImage(ctx, "library-local", folder, coverBytes, filter, now)
	if err != nil {
		t.Fatalf("SetFolderCoverImage: %v", err)
	}
	if withCover.CoverToken == "" || withCover.CoverURL == "" {
		t.Fatalf("missing cover url/token: %+v", withCover)
	}
	gotBytes, err := st.ReadFolderCoverImage(ctx, "library-local", withCover.CoverToken, filter)
	if err != nil || string(gotBytes) != string(coverBytes) {
		t.Fatalf("ReadFolderCoverImage = %q, %v", gotBytes, err)
	}

	// Renaming the folder must migrate its metadata & cover override.
	renamed, err := st.RenameManagedPath(ctx, "library-local", folder, "Top Picks", filter)
	if err != nil {
		t.Fatalf("RenameManagedPath: %v", err)
	}
	migrated, err := st.FolderMetadata(ctx, "library-local", renamed.Path, filter)
	if err != nil {
		t.Fatalf("FolderMetadata after rename: %v", err)
	}
	if migrated.Title != "Curated Favorites" || migrated.CoverToken != withCover.CoverToken {
		t.Fatalf("migrated metadata = %+v, want preserved title and cover", migrated)
	}
}
