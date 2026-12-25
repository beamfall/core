package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestManagedRenameAndMoveOntoExternallyDeletedPath(t *testing.T) {
	t.Run("rename file", func(t *testing.T) {
		st, root, filter := setupManagedStalePathTest(t)
		ctx := t.Context()

		srcPath := filepath.Join(root, "source.mkv")
		stalePath := filepath.Join(root, "target.mkv")
		writeAndImport := func(path, content, title string) ImportMediaFile {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			imp := versionImport("library-local", path, title)
			if _, _, err := st.ImportMediaFile(ctx, imp); err != nil {
				t.Fatal(err)
			}
			return imp
		}
		src := writeAndImport(srcPath, "source-bytes", "Source")
		stale := writeAndImport(stalePath, "stale-bytes", "Stale")
		if err := os.Remove(stalePath); err != nil {
			t.Fatal(err)
		}

		moved, err := st.RenameManagedPath(ctx, "library-local", srcPath, "target.mkv", filter)
		if err != nil {
			t.Fatalf("RenameManagedPath onto externally-deleted path: %v", err)
		}
		if moved.Path != stalePath {
			t.Fatalf("moved.Path = %q, want %q", moved.Path, stalePath)
		}
		assertMediaFileState(t, st, src.ContentFingerprint, stalePath, false)
		assertMediaFileState(t, st, stale.ContentFingerprint, stalePath, true)
	})

	t.Run("move file", func(t *testing.T) {
		st, root, filter := setupManagedStalePathTest(t)
		ctx := t.Context()

		srcDir := filepath.Join(root, "incoming")
		dstDir := filepath.Join(root, "archive")
		for _, dir := range []string{srcDir, dstDir} {
			if err := os.Mkdir(dir, 0o750); err != nil {
				t.Fatal(err)
			}
		}
		srcPath := filepath.Join(srcDir, "clip.mkv")
		stalePath := filepath.Join(dstDir, "clip.mkv")
		if err := os.WriteFile(srcPath, []byte("new-clip"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stalePath, []byte("old-clip"), 0o600); err != nil {
			t.Fatal(err)
		}
		src := versionImport("library-local", srcPath, "New Clip")
		stale := versionImport("library-local", stalePath, "Old Clip")
		for _, imp := range []ImportMediaFile{src, stale} {
			if _, _, err := st.ImportMediaFile(ctx, imp); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(stalePath); err != nil {
			t.Fatal(err)
		}

		moved, err := st.MoveManagedPath(ctx, "library-local", srcPath, dstDir, filter)
		if err != nil {
			t.Fatalf("MoveManagedPath onto externally-deleted path: %v", err)
		}
		if moved.Path != stalePath {
			t.Fatalf("moved.Path = %q, want %q", moved.Path, stalePath)
		}
		assertMediaFileState(t, st, src.ContentFingerprint, stalePath, false)
		assertMediaFileState(t, st, stale.ContentFingerprint, stalePath, true)
	})

	t.Run("rename folder", func(t *testing.T) {
		st, root, filter := setupManagedStalePathTest(t)
		ctx := t.Context()

		srcDir := filepath.Join(root, "old-dir")
		dstDir := filepath.Join(root, "new-dir")
		for _, dir := range []string{srcDir, dstDir} {
			if err := os.Mkdir(dir, 0o750); err != nil {
				t.Fatal(err)
			}
		}
		srcFile := filepath.Join(srcDir, "item.mkv")
		staleMatch := filepath.Join(dstDir, "item.mkv")
		staleExtra := filepath.Join(dstDir, "extra.mkv")
		for path, content := range map[string]string{
			srcFile:    "moving-item",
			staleMatch: "stale-match",
			staleExtra: "stale-extra",
		} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		src := versionImport("library-local", srcFile, "Moving Item")
		match := versionImport("library-local", staleMatch, "Stale Match")
		extra := versionImport("library-local", staleExtra, "Stale Extra")
		for _, imp := range []ImportMediaFile{src, match, extra} {
			if _, _, err := st.ImportMediaFile(ctx, imp); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.RemoveAll(dstDir); err != nil {
			t.Fatal(err)
		}

		moved, err := st.RenameManagedPath(ctx, "library-local", srcDir, "new-dir", filter)
		if err != nil {
			t.Fatalf("RenameManagedPath folder onto externally-deleted path: %v", err)
		}
		if moved.Path != dstDir {
			t.Fatalf("moved.Path = %q, want %q", moved.Path, dstDir)
		}
		assertMediaFileState(t, st, src.ContentFingerprint, staleMatch, false)
		assertMediaFileState(t, st, match.ContentFingerprint, staleMatch, true)
		assertMediaFileState(t, st, extra.ContentFingerprint, staleExtra, true)
	})

	t.Run("move managed media", func(t *testing.T) {
		st, root, filter := setupManagedStalePathTest(t)
		ctx := t.Context()

		srcDir := filepath.Join(root, "incoming")
		dstDir := filepath.Join(root, "archive")
		for _, dir := range []string{srcDir, dstDir} {
			if err := os.Mkdir(dir, 0o750); err != nil {
				t.Fatal(err)
			}
		}
		srcPath := filepath.Join(srcDir, "clip.mkv")
		stalePath := filepath.Join(dstDir, "clip.mkv")
		for path, content := range map[string]string{
			srcPath:   "new-clip",
			stalePath: "old-clip",
		} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		src := versionImport("library-local", srcPath, "New Clip")
		stale := versionImport("library-local", stalePath, "Old Clip")
		for _, imp := range []ImportMediaFile{src, stale} {
			if _, _, err := st.ImportMediaFile(ctx, imp); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(stalePath); err != nil {
			t.Fatal(err)
		}

		res, err := st.ExecuteManagedMediaMove(ctx, "library-local", []string{srcPath}, "library-local", dstDir, filter, time.Now().UTC().Truncate(time.Millisecond))
		if err != nil {
			t.Fatalf("ExecuteManagedMediaMove onto externally-deleted path: %v", err)
		}
		if res.MovedCount != 1 {
			t.Fatalf("res.MovedCount = %d, want 1", res.MovedCount)
		}
		assertMediaFileState(t, st, src.ContentFingerprint, stalePath, false)
		assertMediaFileState(t, st, stale.ContentFingerprint, stalePath, true)
	})
}

func TestRestoreManagedPathOntoExternallyDeletedPath(t *testing.T) {
	for _, kind := range []string{"file", "folder"} {
		t.Run(kind, func(t *testing.T) {
			st, root, filter := setupManagedStalePathTest(t)
			ctx := t.Context()

			dir := filepath.Join(root, "films")
			if err := os.Mkdir(dir, 0o750); err != nil {
				t.Fatal(err)
			}
			origPath := filepath.Join(dir, "harbor.mkv")
			if err := os.WriteFile(origPath, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			orig := versionImport("library-local", origPath, "Harbor Original")
			if _, _, err := st.ImportMediaFile(ctx, orig); err != nil {
				t.Fatal(err)
			}
			target := origPath
			if kind == "folder" {
				target = dir
			}
			now := time.Now().UTC().Truncate(time.Millisecond)
			trash, err := st.DeleteManagedPath(ctx, "library-local", target, filter, now)
			if err != nil {
				t.Fatalf("DeleteManagedPath: %v", err)
			}

			// A replacement file is later created and scanned at the original
			// path, then deleted outside Beamfall before the restore runs.
			if err := os.MkdirAll(dir, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(origPath, []byte("replacement"), 0o600); err != nil {
				t.Fatal(err)
			}
			stale := versionImport("library-local", origPath, "Harbor Replacement")
			stale.ContentFingerprint = HashMediaFilePath(origPath + "#replacement")
			if _, _, err := st.ImportMediaFile(ctx, stale); err != nil {
				t.Fatal(err)
			}
			if kind == "folder" {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Remove(origPath); err != nil {
					t.Fatal(err)
				}
			}

			restored, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, now.Add(time.Minute))
			if err != nil {
				t.Fatalf("RestoreManagedPath onto externally-deleted path: %v", err)
			}
			if restored.Path != target {
				t.Fatalf("restored.Path = %q, want %q", restored.Path, target)
			}
			assertMediaFileState(t, st, orig.ContentFingerprint, origPath, false)
			assertMediaFileState(t, st, stale.ContentFingerprint, origPath, true)
		})
	}

	t.Run("preserves already-reactivated identical bytes row", func(t *testing.T) {
		for _, kind := range []string{"file", "folder"} {
			t.Run(kind, func(t *testing.T) {
				st, root, filter := setupManagedStalePathTest(t)
				ctx := t.Context()

				dir := filepath.Join(root, "films")
				if err := os.Mkdir(dir, 0o750); err != nil {
					t.Fatal(err)
				}
				origPath := filepath.Join(dir, "harbor.mkv")
				body := []byte("identical-harbor-bytes")
				if err := os.WriteFile(origPath, body, 0o600); err != nil {
					t.Fatal(err)
				}
				orig := versionImport("library-local", origPath, "Harbor")
				fp, err := HashMediaFileContent(origPath)
				if err != nil {
					t.Fatal(err)
				}
				orig.ContentFingerprint = fp
				if _, _, err := st.ImportMediaFile(ctx, orig); err != nil {
					t.Fatal(err)
				}
				target := origPath
				if kind == "folder" {
					target = dir
				}
				now := time.Now().UTC().Truncate(time.Millisecond)
				trash, err := st.DeleteManagedPath(ctx, "library-local", target, filter, now)
				if err != nil {
					t.Fatalf("DeleteManagedPath: %v", err)
				}

				// Recreate identical bytes at the original path and re-import
				// (mirroring a scan), which reuses the original fingerprint and
				// clears missing_at_ms. Then delete that replacement externally.
				if err := os.MkdirAll(dir, 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(origPath, body, 0o600); err != nil {
					t.Fatal(err)
				}
				if _, _, err := st.ImportMediaFile(ctx, orig); err != nil {
					t.Fatal(err)
				}
				assertMediaFileState(t, st, orig.ContentFingerprint, origPath, false)
				if kind == "folder" {
					if err := os.RemoveAll(dir); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.Remove(origPath); err != nil {
						t.Fatal(err)
					}
				}

				restored, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, now.Add(time.Minute))
				if err != nil {
					t.Fatalf("RestoreManagedPath: %v", err)
				}
				if restored.Path != target {
					t.Fatalf("restored.Path = %q, want %q", restored.Path, target)
				}
				assertMediaFileState(t, st, orig.ContentFingerprint, origPath, false)
			})
		}
	})

	t.Run("folder restore clears stale extra child", func(t *testing.T) {
		st, root, filter := setupManagedStalePathTest(t)
		ctx := t.Context()

		dir := filepath.Join(root, "films")
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		origPath := filepath.Join(dir, "a.mkv")
		if err := os.WriteFile(origPath, []byte("alpha-original"), 0o600); err != nil {
			t.Fatal(err)
		}
		orig := versionImport("library-local", origPath, "Alpha")
		fp, err := HashMediaFileContent(origPath)
		if err != nil {
			t.Fatal(err)
		}
		orig.ContentFingerprint = fp
		if _, _, err := st.ImportMediaFile(ctx, orig); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Millisecond)
		trash, err := st.DeleteManagedPath(ctx, "library-local", dir, filter, now)
		if err != nil {
			t.Fatalf("DeleteManagedPath: %v", err)
		}

		// Recreate the folder with an extra file whose name is absent from the
		// trashed folder, scan it, then delete the folder externally.
		extraPath := filepath.Join(dir, "extra.mkv")
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(extraPath, []byte("stale-extra-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		extra := versionImport("library-local", extraPath, "Extra")
		extraFP, err := HashMediaFileContent(extraPath)
		if err != nil {
			t.Fatal(err)
		}
		extra.ContentFingerprint = extraFP
		if _, _, err := st.ImportMediaFile(ctx, extra); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}

		if _, err := st.RestoreManagedPath(ctx, "library-local", trash.TrashID, filter, now.Add(time.Minute)); err != nil {
			t.Fatalf("RestoreManagedPath: %v", err)
		}
		assertMediaFileState(t, st, orig.ContentFingerprint, origPath, false)
		assertMediaFileState(t, st, extra.ContentFingerprint, extraPath, true)
	})
}

func TestBatchRenameAndExcludedSiblingPreserveMovingRows(t *testing.T) {
	t.Run("batch rename chain onto externally-deleted tail", func(t *testing.T) {
		st, root, filter := setupManagedStalePathTest(t)
		ctx := t.Context()

		pathA := filepath.Join(root, "a.mkv")
		pathB := filepath.Join(root, "b.mkv")
		pathC := filepath.Join(root, "c.mkv")
		for path, content := range map[string]string{
			pathA: "alpha",
			pathB: "beta",
			pathC: "stale-gamma",
		} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		impA := versionImport("library-local", pathA, "Alpha")
		impB := versionImport("library-local", pathB, "Beta")
		impC := versionImport("library-local", pathC, "Stale Gamma")
		for _, imp := range []ImportMediaFile{impA, impB, impC} {
			if _, _, err := st.ImportMediaFile(ctx, imp); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(pathC); err != nil {
			t.Fatal(err)
		}

		// b moves onto externally-deleted c (stale C must be marked missing);
		// a reuses b freed by the same batch (B must NOT be marked missing).
		now := time.Now().UTC().Truncate(time.Millisecond)
		batch, err := st.BatchRenameManagedPaths(ctx, "library-local", []ManagedPathRename{
			{Path: pathB, Name: "c.mkv"},
			{Path: pathA, Name: "b.mkv"},
		}, filter, now)
		if err != nil {
			t.Fatalf("BatchRenameManagedPaths chain: %v", err)
		}
		if batch.Affected != 2 {
			t.Fatalf("batch.Affected = %d, want 2", batch.Affected)
		}
		assertMediaFileState(t, st, impB.ContentFingerprint, pathC, false)
		assertMediaFileState(t, st, impA.ContentFingerprint, pathB, false)
		assertMediaFileState(t, st, impC.ContentFingerprint, pathC, true)
	})

	t.Run("updateManagedMediaPathsTx does not mark batch-excluded sibling missing", func(t *testing.T) {
		st, root, _ := setupManagedStalePathTest(t)
		ctx := t.Context()

		pathA := filepath.Join(root, "a.mkv")
		pathB := filepath.Join(root, "b.mkv")
		pathC := filepath.Join(root, "c.mkv")
		for path, content := range map[string]string{
			pathA: "alpha",
			pathB: "beta",
			pathC: "stale-gamma",
		} {
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		impA := versionImport("library-local", pathA, "Alpha")
		impB := versionImport("library-local", pathB, "Beta")
		impC := versionImport("library-local", pathC, "Stale Gamma")
		for _, imp := range []ImportMediaFile{impA, impB, impC} {
			if _, _, err := st.ImportMediaFile(ctx, imp); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(pathC); err != nil {
			t.Fatal(err)
		}

		tx, err := st.catalogW.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()

		// Simulate a multi-item batch where both A and B are moving. Even if
		// A's target check runs while B still occupies pathB, exclude keeps B
		// live while stale C (outside the batch) is marked missing.
		exclude := map[string]bool{
			impA.ContentFingerprint: true,
			impB.ContentFingerprint: true,
		}
		now := time.Now().UTC().Truncate(time.Millisecond)
		if err := markStaleManagedMediaMissingTx(ctx, tx, pathB, "file", false, now, exclude); err != nil {
			t.Fatalf("markStaleManagedMediaMissingTx(pathB): %v", err)
		}
		if err := updateManagedMediaPathsTx(ctx, tx, pathB, pathC, "file", false, false, now, exclude); err != nil {
			t.Fatalf("updateManagedMediaPathsTx(pathB -> pathC): %v", err)
		}
		if err := updateManagedMediaPathsTx(ctx, tx, pathA, pathB, "file", false, false, now, exclude); err != nil {
			t.Fatalf("updateManagedMediaPathsTx(pathA -> pathB): %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		assertMediaFileState(t, st, impB.ContentFingerprint, pathC, false)
		assertMediaFileState(t, st, impA.ContentFingerprint, pathB, false)
		assertMediaFileState(t, st, impC.ContentFingerprint, pathC, true)
	})

	t.Run("restoreManagedMediaAliasesTx preserves row across case-only alias spellings", func(t *testing.T) {
		st, root, _ := setupManagedStalePathTest(t)
		ctx := t.Context()

		upperPath := filepath.Join(root, "Media", "harbor.mkv")
		lowerPath := filepath.Join(root, "media", "harbor.mkv")
		stalePath := filepath.Join(root, "Media", "harbor.mkv")
		orig := versionImport("library-local", upperPath, "Harbor Original")
		stale := versionImport("library-local", stalePath, "Harbor Stale")
		stale.ContentFingerprint = HashMediaFilePath(stalePath + "#stale")
		deletedAt := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Minute)
		now := deletedAt.Add(time.Minute)

		if _, _, err := st.ImportMediaFile(ctx, orig); err != nil {
			t.Fatal(err)
		}
		if _, err := st.catalogW.ExecContext(ctx,
			`UPDATE media_file SET missing_at_ms = ? WHERE content_fingerprint = ?`,
			timeToMillis(deletedAt), orig.ContentFingerprint,
		); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.ImportMediaFile(ctx, stale); err != nil {
			t.Fatal(err)
		}

		tx, err := st.catalogW.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()

		// Both alias spellings match orig when foldCase is true. The first
		// spelling marks stale missing and restores orig; the second finds no
		// missing row but must keep orig excluded and live.
		if err := restoreManagedMediaAliasesTx(ctx, tx, []string{upperPath, lowerPath}, "file", true, deletedAt, now, nil); err != nil {
			t.Fatalf("restoreManagedMediaAliasesTx: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		assertMediaFileState(t, st, orig.ContentFingerprint, upperPath, false)
		assertMediaFileState(t, st, stale.ContentFingerprint, stalePath, true)
	})

	t.Run("updateManagedMediaPathAliasesTx preserves row across case-only alias spellings", func(t *testing.T) {
		st, root, _ := setupManagedStalePathTest(t)
		ctx := t.Context()

		oldUpper := filepath.Join(root, "Media", "a.mkv")
		oldLower := filepath.Join(root, "media", "a.mkv")
		newUpper := filepath.Join(root, "Media", "b.mkv")
		newLower := filepath.Join(root, "media", "b.mkv")

		src := versionImport("library-local", oldUpper, "Alpha")
		stale := versionImport("library-local", newUpper, "Stale Beta")
		for _, imp := range []ImportMediaFile{src, stale} {
			if _, _, err := st.ImportMediaFile(ctx, imp); err != nil {
				t.Fatal(err)
			}
		}

		tx, err := st.catalogW.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()

		now := time.Now().UTC().Truncate(time.Millisecond)
		if err := updateManagedMediaPathAliasesTx(ctx, tx, []string{oldUpper, oldLower}, []string{newUpper, newLower}, "file", true, true, now); err != nil {
			t.Fatalf("updateManagedMediaPathAliasesTx: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		assertMediaFileState(t, st, src.ContentFingerprint, newUpper, false)
		assertMediaFileState(t, st, stale.ContentFingerprint, newUpper, true)
	})

	t.Run("updateManagedMediaPathsTx uses destination foldCase for stale cleanup", func(t *testing.T) {
		st, root, _ := setupManagedStalePathTest(t)
		ctx := t.Context()

		srcPath := filepath.Join(root, "src", "Clip.mkv")
		dstPath := filepath.Join(root, "dst", "Clip.mkv")
		dstCaseSibling := filepath.Join(root, "dst", "clip.mkv")

		src := versionImport("library-local", srcPath, "Moving Clip")
		sibling := versionImport("library-local", dstCaseSibling, "Real Lowercase Clip")
		for _, imp := range []ImportMediaFile{src, sibling} {
			if _, _, err := st.ImportMediaFile(ctx, imp); err != nil {
				t.Fatal(err)
			}
		}

		tx, err := st.catalogW.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()

		// Source ignores case (srcFoldCase=true), destination is case-sensitive
		// (dstFoldCase=false): moving Clip.mkv must not mark real clip.mkv missing.
		now := time.Now().UTC().Truncate(time.Millisecond)
		if err := updateManagedMediaPathsTx(ctx, tx, srcPath, dstPath, "file", true, false, now, nil); err != nil {
			t.Fatalf("updateManagedMediaPathsTx: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		assertMediaFileState(t, st, src.ContentFingerprint, dstPath, false)
		assertMediaFileState(t, st, sibling.ContentFingerprint, dstCaseSibling, false)
	})

	t.Run("restoreManagedMediaAliasesTx clears case-variant stale replacement on folding volume", func(t *testing.T) {
		st, root, _ := setupManagedStalePathTest(t)
		ctx := t.Context()

		origPath := filepath.Join(root, "Harbor.mkv")
		stalePath := filepath.Join(root, "harbor.mkv")
		if err := os.WriteFile(origPath, []byte("original-harbor-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		origFP, err := HashMediaFileContent(origPath)
		if err != nil {
			t.Fatal(err)
		}
		// Different bytes than the restored file on disk.
		staleTmp := filepath.Join(root, "replacement.tmp")
		if err := os.WriteFile(staleTmp, []byte("different-replacement-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		staleFP, err := HashMediaFileContent(staleTmp)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(staleTmp); err != nil {
			t.Fatal(err)
		}

		orig := versionImport("library-local", origPath, "Harbor Original")
		orig.ContentFingerprint = origFP
		stale := versionImport("library-local", stalePath, "Harbor Replacement")
		stale.ContentFingerprint = staleFP
		deletedAt := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Minute)
		now := deletedAt.Add(time.Minute)

		if _, _, err := st.ImportMediaFile(ctx, orig); err != nil {
			t.Fatal(err)
		}
		if _, err := st.catalogW.ExecContext(ctx,
			`UPDATE media_file SET missing_at_ms = ? WHERE content_fingerprint = ?`,
			timeToMillis(deletedAt), orig.ContentFingerprint,
		); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.ImportMediaFile(ctx, stale); err != nil {
			t.Fatal(err)
		}

		libraryRoot, err := os.OpenRoot(root)
		if err != nil {
			t.Fatal(err)
		}
		defer libraryRoot.Close()

		tx, err := st.catalogW.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()

		preserve := func(aliasPath string, row managedMediaRow) bool {
			return restoredMediaRowMatchesDisk(ctx, libraryRoot, "Harbor.mkv", aliasPath, row)
		}
		if err := restoreManagedMediaAliasesTx(ctx, tx, []string{origPath}, "file", true, deletedAt, now, preserve); err != nil {
			t.Fatalf("restoreManagedMediaAliasesTx: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		assertMediaFileState(t, st, orig.ContentFingerprint, origPath, false)
		assertMediaFileState(t, st, stale.ContentFingerprint, stalePath, true)
	})

	t.Run("restoreManagedMediaAliasesTx marks identical-bytes replacement missing when deleted row reclaims its path", func(t *testing.T) {
		st, root, _ := setupManagedStalePathTest(t)
		ctx := t.Context()

		origPath := filepath.Join(root, "SameBytes.mkv")
		data := []byte("identical-bytes-sample1-vs-sha256")
		if err := os.WriteFile(origPath, data, 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(origPath)
		if err != nil {
			t.Fatal(err)
		}
		sampleFP, err := SampleMediaFileContentAt(ctx, f, int64(len(data)))
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		shaFP, err := HashMediaFileContent(origPath)
		if err != nil {
			t.Fatal(err)
		}
		if sampleFP == shaFP {
			t.Fatalf("expected distinct sample1 and sha256 fingerprints, both %q", sampleFP)
		}

		orig := versionImport("library-local", origPath, "Original Sample1")
		orig.ContentFingerprint = sampleFP
		repl := versionImport("library-local", origPath, "Replacement SHA256")
		repl.ContentFingerprint = shaFP
		deletedAt := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Minute)
		now := deletedAt.Add(time.Minute)

		if _, _, err := st.ImportMediaFile(ctx, orig); err != nil {
			t.Fatal(err)
		}
		if _, err := st.catalogW.ExecContext(ctx,
			`UPDATE media_file SET missing_at_ms = ? WHERE content_fingerprint = ?`,
			timeToMillis(deletedAt), orig.ContentFingerprint,
		); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.ImportMediaFile(ctx, repl); err != nil {
			t.Fatal(err)
		}

		libraryRoot, err := os.OpenRoot(root)
		if err != nil {
			t.Fatal(err)
		}
		defer libraryRoot.Close()

		tx, err := st.catalogW.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()

		preserve := func(aliasPath string, row managedMediaRow) bool {
			return restoredMediaRowMatchesDisk(ctx, libraryRoot, "SameBytes.mkv", aliasPath, row)
		}
		if err := restoreManagedMediaAliasesTx(ctx, tx, []string{origPath}, "file", false, deletedAt, now, preserve); err != nil {
			t.Fatalf("restoreManagedMediaAliasesTx: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}

		assertMediaFileState(t, st, orig.ContentFingerprint, origPath, false)
		assertMediaFileState(t, st, repl.ContentFingerprint, origPath, true)
	})
}

func setupManagedStalePathTest(t *testing.T) (*Store, string, LibraryFilter) {
	t.Helper()
	st := openSeeded(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(t.Context(), "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	return st, root, LibraryFilter{AllLibraries: true}
}

func assertMediaFileState(t *testing.T, st *Store, fingerprint, wantPath string, wantMissing bool) {
	t.Helper()
	var gotPath string
	var missingAt *int64
	err := st.catalogR.QueryRowContext(t.Context(),
		`SELECT path, missing_at_ms FROM media_file WHERE content_fingerprint = ?`, fingerprint,
	).Scan(&gotPath, &missingAt)
	if err != nil {
		t.Fatalf("query media_file %s: %v", fingerprint, err)
	}
	if gotPath != wantPath {
		t.Fatalf("media_file %s path = %q, want %q", fingerprint, gotPath, wantPath)
	}
	gotMissing := missingAt != nil
	if gotMissing != wantMissing {
		t.Fatalf("media_file %s missing = %v (missing_at_ms=%v), want %v", fingerprint, gotMissing, missingAt, wantMissing)
	}
}
