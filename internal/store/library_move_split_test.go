package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// splitFixture is an item with two files in one Library, and a second Library.
type splitFixture struct {
	st                   *Store
	item                 MediaID
	from, to             LibraryID
	first, second        string
	source, destination  string
	movedFirst, movedTwo string
}

func newSplitFixture(t *testing.T) splitFixture {
	t.Helper()
	st, root := namingLibrary(t)
	profiles, err := st.Profiles(t.Context())
	writeScopeOK(t, err)
	other, err := st.CreateLibrary(t.Context(), "Destination", false, "", profiles[0].ID)
	writeScopeOK(t, err)
	dest, err := filepath.EvalSymlinks(t.TempDir())
	writeScopeOK(t, err)
	writeScopeOK(t, st.SetLibraryRoots(t.Context(), other.ID, []string{dest}))
	f := splitFixture{st: st, from: undoScopeLibrary, to: other.ID, source: root, destination: dest,
		first: filepath.Join(root, "Item", "part1.mp4"), second: filepath.Join(root, "Item", "part2.mp4"),
		movedFirst: filepath.Join(dest, "part1.mp4"), movedTwo: filepath.Join(dest, "part2.mp4")}
	f.item = importFileOnDisk(t, st, f.from, f.first, "Item", "a")
	stray := importFileOnDisk(t, st, f.from, f.second, "Stray", "b")
	execWriteScopeSQL(t, st, `UPDATE media_file SET media_id = ?, part_ordinal = part_ordinal + 1 WHERE media_id = ?`, f.item, stray)
	return f
}

func (f splitFixture) request(paths ...string) FilePlanRequest {
	return FilePlanRequest{LibraryID: f.from, Kind: FilePlanMove, Paths: paths, DestinationLibrary: f.to, DestinationFolder: f.destination}
}

func (f splitFixture) preview(t *testing.T, req FilePlanRequest) FilePlan {
	t.Helper()
	plan, err := f.st.FilePlanPreview(t.Context(), req, nil, everyLibrary)
	writeScopeOK(t, err)
	return plan
}

func (f splitFixture) apply(t *testing.T, req FilePlanRequest) (string, error) {
	t.Helper()
	req.ExpectedPlanHash = f.preview(t, req).PlanHash
	batch, _, err := f.st.FilePlanApply(t.Context(), req, nil, everyLibrary, time.Now())
	return batch.ID, err
}

func (f splitFixture) check(t *testing.T, library LibraryID, paths ...string) {
	t.Helper()
	var got LibraryID
	writeScopeOK(t, f.st.catalogR.QueryRowContext(context.Background(), `SELECT library_id FROM media WHERE id = ?`, f.item).Scan(&got))
	if got != library {
		t.Errorf("the item is in Library %q, want %q", got, library)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

// An item goes to another Library with all of its files or not at all.
func TestMoveToAnotherLibraryKeepsAnItemWhole(t *testing.T) {
	t.Run("one of two files", func(t *testing.T) {
		f := newSplitFixture(t)
		plan := f.preview(t, f.request(f.first))
		if len(plan.Actions) != 1 || !plan.HasConflicts || plan.Actions[0].ConflictMsg != string(errMoveSplitsMedia) {
			t.Errorf("the preview does not refuse the move: %+v", plan)
		}
		if _, err := f.apply(t, f.request(f.first)); err == nil {
			t.Error("the move was applied")
		}
		if _, err := f.st.ExecuteManagedMediaMove(t.Context(), f.from, []string{f.first}, f.to, f.destination, everyLibrary, time.Now()); err == nil {
			t.Error("the media manager moved the file")
		}
		f.check(t, f.from, f.first, f.second)
	})
	t.Run("the other one is excluded", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.request(f.first, f.second)
		plan := f.preview(t, req)
		if len(plan.Actions) != 2 || plan.HasConflicts {
			t.Fatalf("want two moves, got %+v", plan)
		}
		req.ExcludedIndices = []int{1}
		if _, err := f.apply(t, req); err == nil {
			t.Error("the move was applied without the excluded file")
		}
		f.check(t, f.from, f.first, f.second)
	})
	t.Run("a missing file does not hold the item back", func(t *testing.T) {
		f := newSplitFixture(t)
		execWriteScopeSQL(t, f.st, `UPDATE media_file SET missing_at_ms = 1 WHERE path = ?`, f.second)
		if plan := f.preview(t, f.request(f.first)); !plan.HasConflicts {
			t.Error("a file marked missing is on disk, but would be left")
		}
		writeScopeOK(t, os.Remove(f.second))
		_, err := f.apply(t, f.request(f.first))
		writeScopeOK(t, err)
		f.check(t, f.to, f.movedFirst)
	})
	t.Run("within one Library", func(t *testing.T) {
		f := newSplitFixture(t)
		req := f.request(f.first)
		req.DestinationLibrary, req.DestinationFolder = f.from, f.source
		_, err := f.apply(t, req)
		writeScopeOK(t, err)
		f.check(t, f.from, filepath.Join(f.source, "part1.mp4"), f.second)
	})
	t.Run("the media manager takes both", func(t *testing.T) {
		f := newSplitFixture(t)
		_, err := f.st.ExecuteManagedMediaMove(t.Context(), f.from, []string{f.first, f.second}, f.to, f.destination, everyLibrary, time.Now())
		writeScopeOK(t, err)
		f.check(t, f.to, f.movedFirst, f.movedTwo)
	})
}

func TestUndoOfAMoveToAnotherLibraryKeepsAnItemWhole(t *testing.T) {
	move := func(t *testing.T) (splitFixture, string) {
		f := newSplitFixture(t)
		batch, err := f.apply(t, f.request(f.first, f.second))
		writeScopeOK(t, err)
		f.check(t, f.to, f.movedFirst, f.movedTwo)
		return f, batch
	}
	t.Run("all files", func(t *testing.T) {
		f, batch := move(t)
		_, err := f.st.UndoBatch(t.Context(), batch, everyLibrary, time.Now())
		writeScopeOK(t, err)
		f.check(t, f.from, f.first, f.second)
	})
	t.Run("one cannot go back", func(t *testing.T) {
		f, batch := move(t)
		writeAt(t, f.second, "something else")
		if _, err := f.st.UndoBatch(t.Context(), batch, everyLibrary, time.Now()); err == nil {
			t.Error("the undo split the item")
		}
		f.check(t, f.to, f.movedFirst, f.movedTwo)
		// The batch can still be undone.
		writeScopeOK(t, os.Remove(f.second))
		_, err := f.st.UndoBatch(t.Context(), batch, everyLibrary, time.Now())
		writeScopeOK(t, err)
		f.check(t, f.from, f.first, f.second)
	})
}
