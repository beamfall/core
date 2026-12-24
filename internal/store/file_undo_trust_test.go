package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A trash manifest lies in a Library folder, where anyone who may write files
// there can edit it. Neither an undo nor a restore moves what it names unless
// Core could have trashed it so.
func TestTrashManifestNamesAreNotTrusted(t *testing.T) {
	type trash struct{ root, dir, film, nfo string }
	edit := func(t *testing.T, tr trash, change func(m *managedTrashManifest)) {
		t.Helper()
		path := filepath.Join(tr.dir, "manifest.json")
		raw, err := os.ReadFile(path) //nolint:gosec // test temp path.
		writeScopeOK(t, err)
		var manifest managedTrashManifest
		writeScopeOK(t, json.Unmarshal(raw, &manifest))
		change(&manifest)
		raw, err = json.Marshal(manifest)
		writeScopeOK(t, err)
		writeScopeOK(t, os.WriteFile(path, raw, 0o600)) //nolint:gosec // test temp path.
	}
	link := func(t *testing.T, target, path string) {
		t.Helper()
		writeScopeOK(t, os.RemoveAll(path))
		writeScopeOK(t, os.Symlink(target, path))
	}
	const secret = "not in the trash"
	outside := func(tr trash) string { return filepath.Join(filepath.Dir(tr.root), "outside", "secret.srt") }
	inside := func(tr trash) string { return filepath.Join(tr.root, "other", "secret.srt") }
	named := func(from func(trash) string, change func(t *testing.T, tr trash, rel string)) func(t *testing.T, tr trash) {
		return func(t *testing.T, tr trash) {
			t.Helper()
			rel, err := filepath.Rel(filepath.Join(tr.dir, "companions"), from(tr))
			writeScopeOK(t, err)
			change(t, tr, rel)
		}
	}
	companionName := func(t *testing.T, tr trash, rel string) {
		t.Helper()
		edit(t, tr, func(m *managedTrashManifest) { m.Companions[0].TrashName = rel })
	}
	cases := map[string]func(t *testing.T, tr trash){
		"a name that leaves the Library": named(outside, companionName),
		"a name that leaves the trash":   named(inside, companionName),
		"an absolute name": func(t *testing.T, tr trash) {
			t.Helper()
			companionName(t, tr, outside(tr))
		},
		"a name through the folder itself": func(t *testing.T, tr trash) {
			t.Helper()
			companionName(t, tr, "./000-film.srt")
		},
		"the folder as a name": func(t *testing.T, tr trash) {
			t.Helper()
			companionName(t, tr, "..")
		},
		"a link for the companion": func(t *testing.T, tr trash) {
			t.Helper()
			link(t, outside(tr), filepath.Join(tr.dir, "companions", "000-film.srt"))
		},
		"a link for the folder of companions": func(t *testing.T, tr trash) {
			t.Helper()
			writeAt(t, filepath.Join(tr.root, "other", "000-film.srt"), secret)
			link(t, filepath.Join(tr.root, "other"), filepath.Join(tr.dir, "companions"))
		},
		"a companion for another folder": func(t *testing.T, tr trash) {
			t.Helper()
			edit(t, tr, func(m *managedTrashManifest) {
				m.Companions[0].OriginalPath = filepath.Join(tr.root, "other", "film.srt")
			})
		},
		"a companion for a path with dots": func(t *testing.T, tr trash) {
			t.Helper()
			edit(t, tr, func(m *managedTrashManifest) {
				m.Companions[0].OriginalPath = tr.root + "/in/../in/film.srt"
			})
		},
		"a film for a path with dots": func(t *testing.T, tr trash) {
			t.Helper()
			edit(t, tr, func(m *managedTrashManifest) { m.OriginalPath = tr.root + "/other/../in/film.mp4" })
		},
	}
	setUp := func(t *testing.T) (*Store, BulkOpBatch, trash) {
		t.Helper()
		st, root := namingLibrary(t)
		tr := trash{root: root, film: filepath.Join(root, "in", "film.mp4"), nfo: filepath.Join(root, "in", "film.srt")}
		importFileOnDisk(t, st, undoScopeLibrary, tr.film, "Film", "")
		writeAt(t, tr.nfo, "words")
		writeAt(t, outside(tr), secret)
		t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(outside(tr))) })
		writeAt(t, inside(tr), secret)
		req := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanTrash, Paths: []string{tr.film}}
		batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
		writeScopeOK(t, err)
		dirs, err := filepath.Glob(filepath.Join(managedTrashRoot(root), "*"))
		if err != nil || len(dirs) != 1 {
			t.Fatalf("trash = %v, %v", dirs, err)
		}
		tr.dir = dirs[0]
		assertFileContent(t, filepath.Join(tr.dir, "companions", "000-film.srt"), "words")
		return st, batch, tr
	}
	unmoved := func(t *testing.T, tr trash) {
		t.Helper()
		assertFileContent(t, outside(tr), secret)
		assertFileContent(t, inside(tr), secret)
		assertFileContent(t, filepath.Join(tr.dir, managedTrashEntryName), "Film bytes")
		for _, path := range []string{tr.film, tr.nfo} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: %v, want nothing there", path, err)
			}
		}
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			st, batch, tr := setUp(t)
			tamper(t, tr)
			if undone, err := st.UndoBatch(t.Context(), batch.ID, everyLibrary, time.Unix(1700000060, 0)); err == nil {
				t.Errorf("undo = %+v, want a refusal", undone)
			}
			unmoved(t, tr)
			if _, err := st.RestoreManagedPath(t.Context(), undoScopeLibrary, filepath.Base(tr.dir), everyLibrary, time.Unix(1700000120, 0)); err == nil {
				t.Error("restore was not refused")
			}
			unmoved(t, tr)
		})
	}
	// The journal says where the undone file was. The manifest does not.
	t.Run("undo to another path", func(t *testing.T) {
		st, batch, tr := setUp(t)
		edit(t, tr, func(m *managedTrashManifest) {
			m.OriginalPath, m.Companions = filepath.Join(tr.root, "other", "film.mp4"), nil
		})
		if undone, err := st.UndoBatch(t.Context(), batch.ID, everyLibrary, time.Unix(1700000060, 0)); err == nil {
			t.Errorf("undo = %+v, want a refusal", undone)
		}
		unmoved(t, tr)
	})
	t.Run("a companion left out", func(t *testing.T) {
		st, batch, tr := setUp(t)
		edit(t, tr, func(m *managedTrashManifest) { m.Companions = nil })
		undoPlan(t, st, batch)
		assertFileContent(t, tr.film, "Film bytes")
		assertFileContent(t, tr.nfo, "words")
	})
	// Nor what it is called, when it left, or what came along.
	exec := func(t *testing.T, st *Store, query string, args ...any) {
		t.Helper()
		_, err := st.catalogW.ExecContext(t.Context(), query, args...)
		writeScopeOK(t, err)
	}
	older := func(t *testing.T, st *Store, batch BulkOpBatch) {
		t.Helper()
		exec(t, st, `UPDATE op_batch_path_item SET prior_state = json_remove(prior_state, '$.companions', '$.kind') WHERE batch_id = ?`, batch.ID)
	}
	evil := func(m *managedTrashManifest) {
		m.Companions[0].OriginalPath = filepath.Join(filepath.Dir(m.OriginalPath), "evil.mkv")
	}
	for name, change := range map[string]func(m *managedTrashManifest){
		"another time": func(m *managedTrashManifest) { m.DeletedAt = m.DeletedAt.Add(time.Hour) },
		"another letter case": func(m *managedTrashManifest) {
			m.OriginalPath = filepath.Join(filepath.Dir(m.OriginalPath), "FILM.MP4")
		},
		"another companion": evil,
		"no change":         func(*managedTrashManifest) {},
	} {
		for _, journal := range []string{"", " in an older batch"} {
			if name == "another companion" && journal != "" {
				continue // below
			}
			t.Run(name+journal, func(t *testing.T) {
				st, batch, tr := setUp(t)
				edit(t, tr, change)
				if journal != "" {
					older(t, st, batch)
				}
				if left := undoPlan(t, st, batch); len(left) != 0 {
					t.Errorf("left = %v", left)
				}
				entries, err := os.ReadDir(filepath.Dir(tr.film))
				writeScopeOK(t, err)
				var names []string
				for _, entry := range entries {
					names = append(names, entry.Name())
				}
				if !slices.Equal(names, []string{"film.mp4", "film.srt"}) {
					t.Errorf("restored %v", names)
				}
				var listed int
				writeScopeOK(t, st.catalogR.QueryRowContext(t.Context(),
					`SELECT COUNT(*) FROM media_file WHERE path = ? AND missing_at_ms IS NULL`, tr.film).Scan(&listed))
				if listed != 1 {
					t.Error("the film is back, but the catalog lists it as missing")
				}
			})
		}
	}
	t.Run("another companion in an older batch", func(t *testing.T) {
		st, batch, tr := setUp(t)
		edit(t, tr, evil)
		older(t, st, batch)
		if undone, err := st.UndoBatch(t.Context(), batch.ID, everyLibrary, time.Unix(1700000060, 0)); err == nil {
			t.Errorf("undo = %+v, want a refusal", undone)
		}
		unmoved(t, tr)
	})
	t.Run("a companion left out in an older batch", func(t *testing.T) {
		st, batch, tr := setUp(t)
		edit(t, tr, func(m *managedTrashManifest) { m.Companions = nil })
		older(t, st, batch)
		undoPlan(t, st, batch)
		assertFileContent(t, tr.film, "Film bytes")
		assertFileContent(t, filepath.Join(tr.dir, "companions", "000-film.srt"), "words")
	})
	t.Run("a film that stays missing is reported", func(t *testing.T) {
		st, batch, tr := setUp(t)
		exec(t, st, `UPDATE media_file SET missing_at_ms = missing_at_ms + 1 WHERE path = ?`, tr.film)
		if left := undoPlan(t, st, batch); len(left) != 1 {
			t.Errorf("left = %v, want the film", left)
		}
		assertFileContent(t, tr.film, "Film bytes")
	})
	t.Run("as it was", func(t *testing.T) {
		st, batch, tr := setUp(t)
		if left := undoPlan(t, st, batch); len(left) != 0 {
			t.Fatalf("left = %v", left)
		}
		assertFileContent(t, tr.film, "Film bytes")
		assertFileContent(t, tr.nfo, "words")
	})
}

// Moving the last file of one root to another and removing its folder leaves an
// empty root. The undo knows it from the empty mount point of a drive.
func TestUndoOrganizeThatEmptiedARoot(t *testing.T) {
	setUp := func(t *testing.T) (*Store, BulkOpBatch, string, string) {
		t.Helper()
		st, root := namingLibrary(t)
		from, to := filepath.Join(root, "from"), filepath.Join(root, "to")
		for _, dir := range []string{from, to} {
			writeScopeOK(t, os.Mkdir(dir, 0o700))
		}
		writeScopeOK(t, st.SetLibraryRoots(t.Context(), undoScopeLibrary, []string{from, to}))
		film := filepath.Join(from, "in", "raw.mp4")
		id := importFileOnDisk(t, st, undoScopeLibrary, film, "Film", "")
		req := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanOrganize, MediaIDs: []MediaID{id},
			Organize: &OrganizeOptions{Template: "{title}.{ext}", TargetRoot: to, PruneEmptyDirs: true}}
		batch, err := applyPlan(st, req, nil, previewPlan(t, st, req, nil))
		writeScopeOK(t, err)
		assertFileContent(t, filepath.Join(to, "Film.mp4"), "Film bytes")
		if left, err := os.ReadDir(from); err != nil || len(left) != 0 {
			t.Fatalf("%s holds %v, %v", from, left, err)
		}
		return st, batch, from, film
	}
	const forget = `UPDATE op_batch_path_item SET prior_state = json_remove(prior_state, '$.oldRoot', '$.oldMount', '$.oldMountId') WHERE op = 'rmdir'`
	t.Run("now", func(t *testing.T) {
		st, batch, _, film := setUp(t)
		if left := undoPlan(t, st, batch); len(left) != 0 {
			t.Fatalf("left = %v", left)
		}
		assertFileContent(t, film, "Film bytes")
	})
	t.Run("before the folder was recorded so", func(t *testing.T) {
		st, batch, _, film := setUp(t)
		execWriteScopeSQL(t, st, forget)
		if left := undoPlan(t, st, batch); len(left) != 0 {
			t.Fatalf("left = %v", left)
		}
		assertFileContent(t, film, "Film bytes")
	})
	t.Run("with another empty folder there", func(t *testing.T) {
		st, batch, from, _ := setUp(t)
		execWriteScopeSQL(t, st, forget)
		writeScopeOK(t, os.Rename(from, from+" drive"))
		writeScopeOK(t, os.Mkdir(from, 0o700))
		if _, err := st.UndoBatch(t.Context(), batch.ID, everyLibrary, time.Unix(1700000060, 0)); err == nil || !strings.Contains(err.Error(), "drive") {
			t.Fatalf("undo = %v, want the drive missed", err)
		}
	})
}

// What another request commits while a parse waits for the writer counts.
func TestParseFilenamesApplySeesWhatCameBeforeIt(t *testing.T) {
	st, root := namingLibrary(t)
	locked := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "low one.mp4"), "One", "")
	moved := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "high two.mp4"), "Two", "")
	gone := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "mid three.mp4"), "Three", "")
	held, err := st.catalogW.BeginTx(t.Context(), nil)
	writeScopeOK(t, err)
	defer held.Rollback()
	waits := st.catalogW.Stats().WaitCount
	type outcome struct {
		result ParseFilenamesApplyResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		got, err := st.ParseFilenamesApply(context.WithoutCancel(t.Context()), undoScopeLibrary, nil, "{mood} {title}", false, nil, everyLibrary, time.Now())
		done <- outcome{got, err}
	}()
	for deadline := time.Now().Add(10 * time.Second); st.catalogW.Stats().WaitCount == waits; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the parse never asked for the writer")
		}
	}
	for _, change := range []struct {
		query string
		args  []any
	}{
		{`UPDATE media SET title = 'By hand' WHERE id = ?`, []any{locked}},
		{`INSERT OR REPLACE INTO media_field_provenance(media_id, field, source) VALUES (?, 'title', ?)`, []any{locked, MutationSourceManual}},
		{`UPDATE media_file SET path = ? WHERE media_id = ?`, []any{filepath.Join(root, "calm four.mp4"), moved}},
		{`UPDATE media SET trashed_at_ms = 1 WHERE id = ?`, []any{gone}},
	} {
		_, err := held.ExecContext(t.Context(), change.query, change.args...)
		writeScopeOK(t, err)
	}
	writeScopeOK(t, held.Commit())
	got := <-done
	writeScopeOK(t, got.err)
	if title := coreOf(t, st, locked)[0]; title != "By hand" {
		t.Errorf("a title locked meanwhile = %v", title)
	}
	if mood := fieldsOf(t, st, locked)["mood"].Text; mood != "low" {
		t.Errorf("its mood = %q", mood)
	}
	if title, mood := coreOf(t, st, moved)[0], fieldsOf(t, st, moved)["mood"].Text; title != "four" || mood != "calm" {
		t.Errorf("a file renamed meanwhile = %v, %q", title, mood)
	}
}

// Organize may replace a file the catalog knows, and its undo lists it again.
func TestOrganizeReplacesACatalogedFile(t *testing.T) {
	st, root := namingLibrary(t)
	target, source := filepath.Join(root, "Film.mp4"), filepath.Join(root, "in", "raw.mp4")
	old := importFileOnDisk(t, st, undoScopeLibrary, target, "Old", "")
	film := importFileOnDisk(t, st, undoScopeLibrary, source, "Film", "")
	listed := func(want map[string]MediaID) {
		t.Helper()
		files, err := st.MediaFilesForLibrary(t.Context(), undoScopeLibrary)
		writeScopeOK(t, err)
		got := map[string]MediaID{}
		for _, file := range files {
			if file.MissingAt.IsZero() {
				got[file.Path] = file.MediaID
			}
		}
		if len(got) != len(want) {
			t.Fatalf("listed = %v, want %v", got, want)
		}
		for path, id := range want {
			if got[path] != id {
				t.Fatalf("listed = %v, want %v", got, want)
			}
		}
	}
	before := updatedEvents(t, st, old)
	batch, err := st.OrganizeApplyWithOptions(t.Context(), undoScopeLibrary, OrganizeOptions{
		Template: "Film.{ext}", MediaIDs: []MediaID{film}, CollisionPolicy: OrganizeCollisionTrashExisting,
	}, everyLibrary, time.Unix(1700000000, 0))
	writeScopeOK(t, err)
	assertFileContent(t, target, "Film bytes")
	listed(map[string]MediaID{target: film})
	if now := updatedEvents(t, st, old); now == before {
		t.Error("the replaced Media was not announced")
	}
	if left := undoPlan(t, st, batch); len(left) != 0 {
		t.Fatalf("left = %v", left)
	}
	assertFileContent(t, target, "Old bytes")
	assertFileContent(t, source, "Film bytes")
	listed(map[string]MediaID{target: old, source: film})
}
