package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
)

const (
	undoGoneReason     = "the file is no longer where this change put it"
	undoOccupiedReason = "another file is in its place"
)

// batchUndo puts the files of one batch back. One that is gone, or whose old
// place is no longer inside its Library, is listed in problems and the rest go
// on. Any other failure stops the undo, and rollback returns what moved.
type batchUndo struct {
	store    *Store
	tx       *sql.Tx
	places   *libraryPlaces
	now      time.Time
	journal  tagwrite.Journal
	moves    []pathUndoMove
	problems []UndoProblem
	// stays holds the files that could not be put back, by where they really
	// are: nothing else can be put there.
	stays map[string]bool
}

type putBackResult int

const (
	putBackDone    putBackResult = iota
	putBackFound                 // a file was there already
	putBackGone                  // there is nothing left to put back
	putBackRefused               // it stays where it is
)

func (s *Store) newBatchUndo(ctx context.Context, tx *sql.Tx, now time.Time) (*batchUndo, error) {
	places, err := s.newLibraryPlaces(ctx, tx)
	if err != nil {
		return nil, err
	}
	return &batchUndo{store: s, tx: tx, places: places, now: now, stays: map[string]bool{}}, nil
}

func (u *batchUndo) report(path, reason string) {
	u.problems = append(u.problems, UndoProblem{Path: path, Reason: reason})
}

func (u *batchUndo) rollback(cause error) error {
	err := errors.Join(cause, u.journal.Finish(false))
	for _, m := range slices.Backward(u.moves) {
		err = errors.Join(err, executeManagedMove(m.move, m.dst, m.src))
	}
	return err
}

// place finds the root path lies in now. A refusal is a reason to leave the
// file alone, but a root that is away fails the undo, so it can be tried again.
func (u *batchUndo) place(library LibraryID, path string) (own ownedPath, refusal, err error) {
	u.places.refresh()
	own, refusal = u.places.owner(library, path)
	if refusal != nil {
		return own, refusal, nil
	}
	return own, nil, u.places.available(own)
}

// putBack moves a file or folder from where the batch left it to where it was,
// and reports it when it cannot.
func (u *batchUndo) putBack(library LibraryID, from, to string) (putBackResult, error) {
	target, refusal, err := u.place(library, to)
	if err != nil {
		return putBackRefused, err
	}
	if refusal == nil && (u.stays[target.real] || occupied(from, to)) {
		refusal = errors.New(undoOccupiedReason)
	}
	if refusal != nil {
		if _, err := os.Lstat(from); err == nil { //nolint:gosec // journaled by the batch.
			if dir, err := filepath.EvalSymlinks(filepath.Dir(from)); err == nil {
				u.stays[filepath.Join(dir, filepath.Base(from))] = true
			}
		}
		u.report(to, refusal.Error())
		return putBackRefused, nil
	}
	move, err := u.store.prepareManagedMove(from, to)
	if err == nil {
		err = executeManagedMove(move, from, to)
	}
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Lstat(to); statErr != nil { //nolint:gosec // checked by place above.
			u.report(to, undoGoneReason)
			return putBackGone, nil
		}
		return putBackFound, nil
	}
	if err != nil {
		return putBackRefused, err
	}
	u.moves = append(u.moves, pathUndoMove{src: from, dst: to, move: move})
	return putBackDone, nil
}

// occupied reports that both paths exist and are not two spellings of one file.
func occupied(from, to string) bool {
	source, sourceErr := os.Lstat(from) //nolint:gosec // journaled by the batch.
	target, targetErr := os.Lstat(to)   //nolint:gosec // checked by place in the caller.
	return sourceErr == nil && targetErr == nil && !os.SameFile(source, target)
}

// undoFileMoveTx moves one file and its journaled companions back to their
// prior paths and repoints the catalog. The rows of a file that is gone go back
// too, as its absence is for the next scan to settle.
func (u *batchUndo) undoFileMoveTx(ctx context.Context, item opBatchItem, library LibraryID) error {
	var state fileMoveItemState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return err
	}
	if state.SourceLibraryID != "" {
		library = state.SourceLibraryID
	}
	result, err := u.putBack(library, state.NewPath, state.OldPath)
	if err != nil {
		return err
	}
	restored := map[string]bool{}
	var renamedRels [][2]string
	for _, c := range state.Companions {
		companion, err := u.putBack(library, c.NewPath, c.OldPath)
		if err != nil {
			return err
		}
		restored[c.OldPath] = companion == putBackDone
		if companion != putBackRefused && c.OldRel != c.NewRel && c.OldRel != "" && c.NewRel != "" {
			renamedRels = append(renamedRels, [2]string{c.NewRel, c.OldRel})
		}
	}
	for _, rw := range state.CompanionRewrites {
		if len(rw.OrigBytes) == 0 || !restored[rw.OldPath] {
			continue
		}
		if err := u.restoreText(rw); err != nil {
			u.report(rw.OldPath, "it is back, but its text still names the moved file: "+err.Error())
		}
	}
	if result == putBackRefused {
		return nil // Its rows still name the path it has.
	}
	if _, err := u.tx.ExecContext(ctx,
		`UPDATE media_file SET path = ?, mtime_ms = 0 WHERE media_id = ? AND path = ?`,
		state.OldPath, item.MediaID, state.NewPath); err != nil {
		return err
	}
	if state.SourceLibraryID != "" && state.TargetLibraryID != "" && state.SourceLibraryID != state.TargetLibraryID {
		if _, err := u.tx.ExecContext(ctx,
			`UPDATE media SET library_id = ? WHERE id = ?`,
			state.SourceLibraryID, item.MediaID); err != nil {
			return err
		}
	}
	if len(renamedRels) > 0 {
		if err := updateSidecarCaptionRelPathsTx(ctx, u.tx, state.OldPath, renamedRels); err != nil {
			return err
		}
	}
	_, err = u.tx.ExecContext(ctx,
		`UPDATE subscription_seen_entry SET path = ? WHERE path = ?`,
		state.OldPath, state.NewPath)
	return err
}

func (u *batchUndo) restoreText(rw companionRewriteState) error {
	dir, err := openManagedDir(filepath.Dir(rw.OldPath))
	if err != nil {
		return err
	}
	defer dir.Close()
	name := filepath.Base(rw.OldPath)
	id, err := tagwrite.StatIdentity(dir, name)
	if err != nil {
		return err
	}
	_, err = tagwrite.AtomicWriteFile(dir, name, rw.OrigBytes, &id, tagwrite.WriteOptions{PreserveTimestamps: true, Journal: &u.journal})
	return err
}

// recreateDir makes a folder the batch removed, with the folders above it.
func (u *batchUndo) recreateDir(library LibraryID, dir string) (created bool, err error) {
	own, refusal, err := u.place(library, dir)
	if err != nil {
		return false, err
	}
	if refusal != nil {
		u.report(dir, refusal.Error())
		return false, nil
	}
	if own.path == own.spelled {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o750); err != nil {
		return false, err
	}
	parent, err := openManagedDir(filepath.Dir(dir))
	if err != nil {
		return false, err
	}
	defer parent.Close()
	name := filepath.Base(dir)
	if err := managedParentsAreDirectories(parent, name); err != nil {
		return false, err
	}
	err = parent.Mkdir(name, 0o750)
	if errors.Is(err, os.ErrExist) && removeRespelledFolder(parent, name) {
		err = parent.Mkdir(name, 0o750)
	}
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	return err == nil, err
}

// undoPathMoveTx undoes the rename or move of a folder or of a file with no
// catalog row.
func (u *batchUndo) undoPathMoveTx(ctx context.Context, item opBatchPathItem) error {
	var state pathItemMoveState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return err
	}
	target := state.TargetLibraryID
	if target == "" {
		target = state.LibraryID
	}
	result, err := u.putBack(state.LibraryID, item.TargetPath, item.SourcePath)
	if err != nil || result == putBackGone || result == putBackRefused || !state.IsDir {
		return err
	}
	from, fromErr := u.places.owner(target, item.TargetPath)
	to, toErr := u.places.owner(state.LibraryID, item.SourcePath)
	if err := errors.Join(fromErr, toErr); err != nil {
		return err
	}
	paths, err := u.places.repointManagedMedia(ctx, u.tx, from, to, "folder", u.store.managedPathFoldsCase(item.SourcePath))
	if err != nil {
		return err
	}
	if state.SourceRoot != "" && state.TargetRoot != "" {
		if err := u.store.migrateFolderMetadataOnMoveTx(ctx, u.tx, target, state.LibraryID, state.TargetRoot, state.SourceRoot, item.TargetPath, item.SourcePath, u.now); err != nil {
			return err
		}
	}
	if target == state.LibraryID {
		return nil
	}
	for _, path := range paths {
		if _, err := u.tx.ExecContext(ctx, `UPDATE media SET library_id = ? WHERE id IN (SELECT media_id FROM media_file WHERE path = ?)`, state.LibraryID, path); err != nil {
			return err
		}
	}
	return nil
}

// undoTrashTx takes a file and its companions out of the trash. emptied is the
// trash folder to remove once the undo is committed: one that still holds a
// file stays, so that file can be restored from the trash.
func (u *batchUndo) undoTrashTx(ctx context.Context, item opBatchPathItem, library LibraryID) (emptied string, err error) {
	var state pathItemTrashState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return "", err
	}
	if state.TrashID == "" || state.Root == "" {
		return "", nil
	}
	if _, _, err := u.place(library, item.SourcePath); err != nil {
		return "", err
	}
	trashDir := filepath.Join(managedTrashRoot(state.Root), state.TrashID)
	manifest, err := readManagedTrashManifest(trashDir)
	if errors.Is(err, os.ErrNotExist) {
		// Restored from the trash since, or purged.
		if _, statErr := os.Lstat(item.SourcePath); statErr != nil { //nolint:gosec // journaled by the batch.
			u.report(item.SourcePath, "it is no longer in the trash")
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	result, err := u.putBack(library, manifest.TrashPath, manifest.OriginalPath)
	if err != nil {
		return "", err
	}
	kept := result == putBackRefused
	for _, c := range manifest.Companions {
		companion, err := u.putBack(library, filepath.Join(trashDir, "companions", c.TrashName), c.OriginalPath)
		if err != nil {
			return "", err
		}
		kept = kept || companion == putBackRefused
	}
	if result == putBackDone || result == putBackFound {
		own, err := u.places.owner(library, manifest.OriginalPath)
		if err != nil {
			return "", err
		}
		foldCase := u.store.managedPathFoldsCase(manifest.OriginalPath)
		for _, path := range u.places.spellings(own) {
			if err := restoreManagedMediaTx(ctx, u.tx, path, manifest.Kind, foldCase, u.now); err != nil {
				return "", err
			}
		}
	}
	if kept {
		return "", nil
	}
	return trashDir, nil
}

// undoWriteTags restores the tags of one file, or reports a file that is gone.
func (u *batchUndo) undoWriteTags(ctx context.Context, item opBatchPathItem) error {
	var state pathItemWriteTagsState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return err
	}
	// Writing through a folder that was replaced would change another file.
	if _, refusal, err := u.place(state.LibraryID, item.SourcePath); err != nil || refusal != nil {
		return errors.Join(err, refusal)
	}
	for _, path := range []string{item.SourcePath, filepath.Join(filepath.Dir(item.SourcePath), filepath.Base(item.TargetPath))} {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) { //nolint:gosec // checked by place above.
			u.report(path, undoGoneReason)
			return nil
		}
	}
	return u.store.undoTagWrite(ctx, u.tx, item, state, &u.journal, u.now)
}

// pathItemLibrary names the Library of a journaled path. Older organizer
// journals did not record it.
func (u *batchUndo) pathItemLibrary(item opBatchPathItem) (LibraryID, error) {
	var state pathItemMoveState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return "", err
	}
	library, length := state.LibraryID, 0
	if library != "" {
		return library, nil
	}
	for _, root := range u.places.roots {
		for _, spelled := range []string{root.saved, root.real} {
			if pathWithinRoot(spelled, item.SourcePath) && len(spelled) > length {
				library, length = root.library, len(spelled)
			}
		}
	}
	return library, nil
}

// undoPathItemsTx replays the path items of a batch, last first: either the
// folders it removed, which must exist before files go back into them, or all
// others. dirs are the folders it made, or the trash folders it emptied.
func (u *batchUndo) undoPathItemsTx(ctx context.Context, items []opBatchPathItem, onlyRmdir bool) (reverted int, dirs []string, err error) {
	for _, item := range slices.Backward(items) {
		if onlyRmdir != (item.Op == "rmdir") {
			continue
		}
		library, err := u.pathItemLibrary(item)
		if err != nil {
			return reverted, dirs, err
		}
		switch item.Op {
		case "rmdir":
			created, err := u.recreateDir(library, item.SourcePath)
			if err != nil {
				return reverted, dirs, err
			}
			if created {
				dirs = append(dirs, item.SourcePath)
			}
		case "rename", "move":
			if err := u.undoPathMoveTx(ctx, item); err != nil {
				return reverted, dirs, err
			}
		case "trash":
			emptied, err := u.undoTrashTx(ctx, item, library)
			if err != nil {
				return reverted, dirs, err
			}
			if emptied != "" {
				dirs = append(dirs, emptied)
			}
		case "write-tags":
			if err := u.undoWriteTags(ctx, item); err != nil {
				return reverted, dirs, err
			}
		case "media-core":
			var state pathItemCoreMetadataState
			if err := json.Unmarshal([]byte(item.PriorState), &state); err == nil && state.MediaID != "" {
				if _, err := u.tx.ExecContext(ctx,
					`UPDATE media SET title = ?, year = ?, summary = ? WHERE id = ?`,
					state.Title, state.Year, state.Summary, state.MediaID); err != nil {
					return reverted, dirs, err
				}
			}
		case "read-tags":
		default:
			continue
		}
		reverted++
	}
	return reverted, dirs, nil
}
