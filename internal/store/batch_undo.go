package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
)

const (
	undoGoneReason        = "the file is no longer where this change put it"
	undoOccupiedReason    = "another file is in its place"
	undoUnknownReason     = "it is gone, and the file in its place is not known to be the same one"
	undoFollowsReason     = "it stays with its file, which could not go back"
	undoNoMediaReason     = "its item is no longer in the Library"
	undoTagsChangedReason = "its tags changed after this edit, so they stay as they are"
	undoCoreReason        = "this batch did not record which of the title, year and summary it changed, so they stay as they are"
	undoHeldReason        = "these fields were locked or changed after this batch, so they stay as they are: "
	undoUnlistedReason    = "it is back, but the catalog lists it only after the next scan"
	undoTagsReason        = "the earlier text of these tags is damaged, so they stay as written: "
)

// opNoMedia is the path item that stands in for the journal row of a moved file
// once its Media is purged, as that row goes with the Media.
const opNoMedia = "no-media"

// keepPurgedMovesTx leaves an opNoMedia item for every file of the Media in
// selection that a batch moved and may still be asked to put back.
func keepPurgedMovesTx(ctx context.Context, tx *sql.Tx, selection string, args ...any) error {
	args = append([]any{opNoMedia, opKindOrganize, opKindMove, opKindFileRename}, args...)
	//nolint:gosec // G202: selection is a fixed internal SQL fragment; every value is bound as an argument.
	_, err := tx.ExecContext(ctx, `
		INSERT INTO op_batch_path_item(batch_id, seq, op, source_path, target_path, prior_state)
		SELECT i.batch_id, -1 - i.seq, ?, json_extract(i.prior_state, '$.oldPath'), json_extract(i.prior_state, '$.newPath'),
		       json_object('libraryId', COALESCE(json_extract(i.prior_state, '$.sourceLibraryId'), m.library_id),
		                   'targetLibraryId', COALESCE(json_extract(i.prior_state, '$.targetLibraryId'), ''))
		FROM op_batch_item i
		JOIN op_batch b ON b.id = i.batch_id AND b.undone_at_ms = 0 AND b.kind IN (?, ?, ?)
		JOIN media m ON m.id = i.media_id
		WHERE i.media_id IN (`+selection+`)
	`, args...)
	return err
}

// movedFileState is what the journal knows of a file or folder it moved. Older
// batches lack it.
type movedFileState struct {
	// Step counts the moves of the batch from 1, across both of its journals.
	Step int `json:"step,omitempty"`
	// OldMount and NewMount are the mount points both paths lay on, unless that
	// is the file system everything else is on.
	OldMount string `json:"oldMount,omitempty"`
	NewMount string `json:"newMount,omitempty"`
	// OldMountID and NewMountID tell those drives from others mounted there,
	// where the file system can.
	OldMountID string `json:"oldMountId,omitempty"`
	NewMountID string `json:"newMountId,omitempty"`
	// OldRoot is the stamp of the root it left, which the move may have emptied.
	OldRoot string `json:"oldRoot,omitempty"`
	Stamp   string `json:"stamp,omitempty"`
}

// movedState describes what was moved from one path, in root, to another just
// now. to is empty for a folder that was removed.
func movedState(root, from, to string) movedFileState {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real // The undo looks there too.
	}
	state := movedFileState{OldMount: mountOf(from), OldRoot: movedStamp(root)}
	if state.OldMount != "" {
		state.OldMountID = folderBirth(state.OldMount)
	}
	if to == "" {
		return state
	}
	state.NewMount, state.Stamp = mountOf(to), movedStamp(to)
	if state.NewMount != "" {
		state.NewMountID = folderBirth(state.NewMount)
	}
	return state
}

// movedStamp tells the file at path from another: by size and time, which a
// move by hand keeps, or for a folder by its number in the file system. It is
// empty when nothing is known.
func movedStamp(path string) string {
	info, err := os.Lstat(path) //nolint:gosec // journaled by the batch, or about to be.
	if err != nil {
		return ""
	}
	if !info.IsDir() {
		return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
	}
	identity, _ := mountProbeFileIdentity(info)
	_, inode, _ := strings.Cut(identity, ":") // The device number changes when a drive is mounted again.
	return inode
}

// mountOf returns the mount point path lies on, or "" for the main file system.
func mountOf(path string) string {
	existing, _, err := resolveFolder(filepath.Dir(path))
	if err != nil {
		return ""
	}
	info, err := os.Stat(existing)
	if err != nil {
		return ""
	}
	_, mount, err := mountProbeLocation(existing, info)
	if err != nil || mount == filepath.Dir(mount) {
		return ""
	}
	return mount
}

// batchUndo puts the files of one batch back. One that is gone, or whose old
// place is no longer inside its Library, is listed in problems and the rest go
// on. Any other failure stops the undo, and rollback returns what moved.
type batchUndo struct {
	kind   string
	store  *Store
	tx     *sql.Tx
	places *libraryPlaces
	now    time.Time
	// appliedAt is when the batch ran, and so when the files it trashed left.
	appliedAt time.Time
	journal   tagwrite.Journal
	moves     []pathUndoMove
	problems  []UndoProblem
	// updated is the Media whose files or details this undo put back.
	updated []MediaID
	// returned is the Media this undo brought back to its Library, with the one
	// it came from.
	returned map[MediaID]LibraryID
	// stays holds the files that could not be put back, by where they really
	// are: nothing else can be put there.
	stays map[string]bool
	// embeddedKept is set when tags inside a media file stay as written.
	embeddedKept bool
	lists        undoLists
}

type putBackResult int

const (
	putBackDone    putBackResult = iota
	putBackFound                 // it was there already
	putBackUnknown               // it is gone, and something else may be there
	putBackGone                  // there is nothing left to put back
	putBackRefused               // it stays where it is
)

func (s *Store) newBatchUndo(ctx context.Context, tx *sql.Tx, now time.Time) (*batchUndo, error) {
	places, err := s.newLibraryPlaces(ctx, tx)
	if err != nil {
		return nil, err
	}
	return &batchUndo{store: s, tx: tx, places: places, now: now, stays: map[string]bool{}, returned: map[MediaID]LibraryID{}}, nil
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
// and reports it when it cannot. stamp is what movedStamp said of it.
func (u *batchUndo) putBack(library LibraryID, from, to, stamp string) (putBackResult, error) {
	return u.putBackBy(library, from, to, stamp, func(move managedMove, _ ownedPath) error {
		return executeManagedMove(move, from, to)
	})
}

// putBackBy is putBack with another way to run the prepared move.
func (u *batchUndo) putBackBy(library LibraryID, from, to, stamp string, run func(managedMove, ownedPath) error) (putBackResult, error) {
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
		err = run(move, target)
	}
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Lstat(to); statErr != nil { //nolint:gosec // checked by place above.
			u.report(to, undoGoneReason)
			return putBackGone, nil
		}
		if stamp == "" || movedStamp(to) != stamp {
			u.report(to, undoUnknownReason)
			return putBackUnknown, nil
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
// too, as its absence is for the next scan to settle. Companions stay with a
// file that stays.
func (u *batchUndo) undoFileMoveTx(ctx context.Context, item opBatchItem, library LibraryID) error {
	var state fileMoveItemState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return err
	}
	if state.SourceLibraryID != "" {
		library = state.SourceLibraryID
	}
	result, err := u.putBack(library, state.NewPath, state.OldPath, state.Stamp)
	if err != nil {
		return err
	}
	if result == putBackRefused || result == putBackUnknown {
		for _, c := range state.Companions {
			u.report(c.OldPath, undoFollowsReason)
			u.lists.at[c.NewPath] = c.NewPath
		}
		return nil // The rows still name the path the file had.
	}
	u.lists.back[state.NewPath] = true
	restored := map[string]bool{}
	var renamedRels [][2]string
	for _, c := range state.Companions {
		companion, err := u.putBack(library, c.NewPath, c.OldPath, c.Stamp)
		if err != nil {
			return err
		}
		restored[c.OldPath] = companion == putBackDone
		u.lists.at[c.NewPath] = map[putBackResult]string{putBackDone: c.OldPath, putBackFound: c.OldPath, putBackRefused: c.NewPath}[companion]
		if companion != putBackRefused && companion != putBackUnknown && c.OldRel != c.NewRel && c.OldRel != "" && c.NewRel != "" {
			renamedRels = append(renamedRels, [2]string{c.NewRel, c.OldRel})
		}
	}
	for _, rw := range state.CompanionRewrites {
		if len(rw.OrigBytes) == 0 || !restored[rw.OldPath] || rw.NewPath != "" {
			continue // restoreLists sees to lists once every file is back.
		}
		if err := u.restoreText(rw); err != nil {
			u.report(rw.OldPath, "it is back, but its text still names the moved file: "+err.Error())
		}
	}
	target := state.TargetLibraryID
	if target == "" {
		target = library
	}
	from, fromErr := u.places.owner(target, state.NewPath)
	to, toErr := u.places.owner(library, state.OldPath)
	if toErr != nil {
		return toErr
	}
	foldFrom, foldTo := u.store.managedPathFoldsCase(state.NewPath), u.store.managedPathFoldsCase(state.OldPath)
	stale := fromErr == nil // Without its Library, no rows are left to move.
	// A file that was there before can be the one that a live row there is of.
	if stale && result == putBackFound {
		var free bool
		if stale, free, err = u.staleAtFound(ctx, from, to, foldFrom, foldTo); err != nil {
			return err
		}
		if !free {
			u.report(state.OldPath, undoUnlistedReason)
			return nil
		}
	}
	if stale {
		if err := u.places.markStaleTarget(ctx, u.tx, from, to, foldFrom, foldTo, u.now); err != nil {
			return err
		}
	}
	if err := repointMediaFileTx(ctx, u.tx, item.MediaID, state.NewPath, state.OldPath); err != nil {
		return err
	}
	if state.SourceLibraryID != "" && state.TargetLibraryID != "" && state.SourceLibraryID != state.TargetLibraryID {
		if _, err := u.tx.ExecContext(ctx,
			`UPDATE media SET library_id = ? WHERE id = ?`,
			state.SourceLibraryID, item.MediaID); err != nil {
			return err
		}
		u.returned[item.MediaID] = state.TargetLibraryID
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

// staleAtFound looks at the live rows of other files at to, where an undo found
// the file of the rows at from. They are stale only when the bytes there are
// known to be of the rows at from and not of them. free is false when they are
// not, so that the rows at from cannot take the path.
func (u *batchUndo) staleAtFound(ctx context.Context, from, to ownedPath, foldFrom, foldTo bool) (stale, free bool, err error) {
	moving, err := u.places.liveFingerprints(ctx, u.tx, from, "file", foldFrom)
	if err != nil {
		return false, false, err
	}
	there, err := u.places.liveFingerprints(ctx, u.tx, to, "file", foldTo)
	if err != nil {
		return false, false, err
	}
	maps.DeleteFunc(there, func(fingerprint string, _ bool) bool { return moving[fingerprint] })
	if len(moving) == 0 || len(there) == 0 {
		return false, true, nil
	}
	realRoot := u.places.roots[to.root].real
	rel, err := managedRootRelative(realRoot, to.real)
	if err != nil {
		return false, false, err
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return false, false, err
	}
	defer root.Close()
	ofFile := func(fingerprints map[string]bool) bool {
		for fingerprint := range fingerprints {
			if restoredMediaRowMatchesDisk(ctx, root, rel, to.path, managedMediaRow{fingerprint: fingerprint, path: to.path}) {
				return true
			}
		}
		return false
	}
	stale = ofFile(moving) && !ofFile(there)
	return stale, stale, ctx.Err()
}

// mountPointFiles are the names a system may leave in an empty mount point.
var mountPointFiles = []string{
	".DS_Store", ".Spotlight-V100", ".TemporaryItems", ".Trashes", ".fseventsd",
	"Thumbs.db", "desktop.ini",
}

// checkDrives refuses an undo while a place of the batch looks away: a mount it
// recorded is gone or is another drive, or a root or such a mount is missing,
// unreadable or empty. The undo would fill an empty mount point and be used up.
// A file missing from a place that is there stops nothing.
func (u *batchUndo) checkDrives(items []opBatchItem, pathItems []opBatchPathItem) error {
	mounted := func(point, id string) error {
		if point == "" {
			return nil
		}
		info, err := os.Stat(point) //nolint:gosec // journaled by the batch.
		if err != nil {
			return driveAwayError(point)
		}
		if _, mount, err := mountProbeLocation(point, info); err != nil || mount != point {
			return driveAwayError(point)
		}
		if now := folderBirth(point); id != "" && now != "" && now != id {
			return driveAwayError(point)
		}
		return nil
	}
	// filled refuses an empty place, unless it is the folder with this stamp,
	// which the batch itself may have emptied.
	filled := func(place, stamp string) error {
		if place == "" {
			return nil
		}
		entries, err := os.ReadDir(place)
		if err != nil {
			return driveAwayError(place)
		}
		empty := !slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
			return !slices.Contains(mountPointFiles, entry.Name())
		})
		if empty && (stamp == "" || movedStamp(place) != stamp) {
			return driveAwayError(place)
		}
		return nil
	}
	seen := map[string]bool{}   // Many files share a place.
	left := map[string]string{} // the stamps of the roots files left
	see := func(moved movedFileState, now, old string) error {
		oldRoot, newRoot := u.places.rootByName(old), ""
		if now != "" {
			newRoot = u.places.rootByName(now)
		}
		if moved.OldRoot != "" {
			left[oldRoot] = moved.OldRoot
		}
		key := strings.Join([]string{oldRoot, moved.OldRoot, newRoot, moved.OldMount, moved.OldMountID, moved.NewMount, moved.NewMountID}, "\x00")
		if seen[key] {
			return nil
		}
		seen[key] = true
		for _, err := range []error{
			mounted(moved.OldMount, moved.OldMountID),
			mounted(moved.NewMount, moved.NewMountID),
			filled(moved.NewMount, ""),
			filled(oldRoot, moved.OldRoot),
			filled(newRoot, ""),
		} {
			if err != nil {
				return err
			}
		}
		return nil
	}
	for _, item := range items {
		var state fileMoveItemState
		if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
			return err
		}
		if err := see(state.movedFileState, state.NewPath, state.OldPath); err != nil {
			return err
		}
	}
	for _, item := range pathItems {
		if !slices.Contains([]string{"rename", "move", "trash", "rmdir"}, item.Op) {
			continue
		}
		var state struct{ movedFileState }
		if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
			return err
		}
		if item.Op == "rmdir" && state.OldRoot == "" {
			state.OldRoot = left[u.places.rootByName(item.SourcePath)] // Some batches lack it.
		}
		if err := see(state.movedFileState, item.TargetPath, item.SourcePath); err != nil {
			return err
		}
	}
	// The journal does not say on which drive a file was that got new tags.
	for _, item := range pathItems {
		if item.Op != "write-tags" {
			continue
		}
		if err := see(movedFileState{OldRoot: left[u.places.rootByName(item.SourcePath)]}, "", item.SourcePath); err != nil {
			return err
		}
	}
	return nil
}

// driveAwayError is a function, not a closure in checkDrives: gosec takes a call
// through a func(string) error value for a call of each function of that type,
// and then reports the paths of unrelated ones as tainted (G703).
func driveAwayError(place string) error {
	return ValidationError("the drive of a file to restore is not available: " + place)
}

// rootByName returns the innermost root that holds path by name alone, as a
// drive that is away cannot be asked.
func (p *libraryPlaces) rootByName(path string) string {
	found, length := "", 0
	for _, root := range p.roots {
		for _, spelled := range []string{root.saved, root.real} {
			if pathWithinRoot(spelled, path) && len(spelled) > length {
				found, length = root.real, len(spelled)
			}
		}
	}
	return found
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
	result, err := u.putBack(state.LibraryID, item.TargetPath, item.SourcePath, state.Stamp)
	if err == nil && result != putBackRefused && result != putBackUnknown && u.lists.back != nil {
		u.lists.back[item.TargetPath] = true
	}
	if err != nil || (result != putBackDone && result != putBackFound) || !state.IsDir {
		return err
	}
	from, fromErr := u.places.owner(target, item.TargetPath)
	to, toErr := u.places.owner(state.LibraryID, item.SourcePath)
	if err := errors.Join(fromErr, toErr); err != nil {
		return err
	}
	paths, err := u.places.repointManagedMedia(ctx, u.tx, from, to, "folder",
		u.store.managedPathFoldsCase(item.TargetPath), u.store.managedPathFoldsCase(item.SourcePath), result == putBackDone, u.now)
	if err != nil {
		return err
	}
	media, err := mediaAtPathsTx(ctx, u.tx, paths)
	if err != nil {
		return err
	}
	u.updated = append(u.updated, media...)
	if state.SourceRoot != "" && state.TargetRoot != "" {
		if err := u.store.migrateFolderMetadataOnMoveTx(ctx, u.tx, target, state.LibraryID, state.TargetRoot, state.SourceRoot, item.TargetPath, item.SourcePath, u.now); err != nil {
			return err
		}
	}
	if target == state.LibraryID {
		return nil
	}
	for _, id := range media {
		u.returned[id] = target
	}
	for _, path := range paths {
		if _, err := u.tx.ExecContext(ctx, `UPDATE media SET library_id = ? WHERE id IN (SELECT media_id FROM media_file WHERE path = ? AND missing_at_ms IS NULL)`, state.LibraryID, path); err != nil {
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
	own, refusal, err := u.place(library, item.SourcePath)
	if err != nil {
		return "", err
	}
	trashDir := filepath.Join(managedTrashRoot(state.Root), state.TrashID)
	pinned, err := openManagedTrashEntry(trashDir)
	if errors.Is(err, os.ErrNotExist) {
		// Restored from the trash since, or purged.
		if _, statErr := os.Lstat(item.SourcePath); statErr != nil { //nolint:gosec // journaled by the batch.
			u.report(item.SourcePath, "it is no longer in the trash")
		} else if state.Stamp == "" || movedStamp(item.SourcePath) != state.Stamp {
			u.report(item.SourcePath, undoUnknownReason)
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer pinned.close()
	// The manifest lies in the Library, where others may write. The journal
	// does not, so it says which file this is.
	manifest := pinned.manifest
	named, namedRefusal := u.places.owner(library, manifest.OriginalPath)
	if (refusal == nil) != (namedRefusal == nil) || nameKey(named.real, true, true) != nameKey(own.real, true, true) ||
		state.Kind != "" && manifest.Kind != state.Kind {
		return "", errTrashManifestMismatch(item)
	}
	kind := state.Kind
	if kind == "" {
		kind = "file"
		if pinned.entry != nil && pinned.entry.IsDir() {
			kind = "folder"
		}
	}
	companions := state.Companions
	if companions == nil {
		companions = manifest.Companions
		if err := u.checkOlderCompanions(ctx, item, library, kind, companions); err != nil {
			return "", err
		}
	}
	realRoot, err := filepath.EvalSymlinks(state.Root)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()
	trashDirRel, err := managedRootRelative(state.Root, trashDir)
	if err != nil {
		return "", err
	}
	var backRel string
	result, err := u.putBackBy(library, manifest.TrashPath, item.SourcePath, state.Stamp, func(move managedMove, target ownedPath) error {
		rel, err := managedRootRelative(realRoot, target.real)
		if err != nil {
			return err
		}
		backRel = rel
		return pinned.moveEntryOut(move, root, trashDirRel, rel)
	})
	if err != nil {
		return "", err
	}
	kept := result == putBackRefused
	for _, c := range companions {
		original := filepath.Join(filepath.Dir(item.SourcePath), filepath.Base(c.OriginalPath))
		if result == putBackRefused || result == putBackUnknown {
			u.report(original, undoFollowsReason)
			kept = true
			continue
		}
		companion, err := u.putBackBy(library, filepath.Join(trashDir, managedTrashCompanionsName, c.TrashName), original, "", func(move managedMove, target ownedPath) error {
			rel, err := managedRootRelative(realRoot, target.real)
			if err != nil {
				return err
			}
			return pinned.moveCompanionOut(move, root, trashDirRel, c.TrashName, rel)
		})
		if err != nil {
			return "", err
		}
		kept = kept || companion == putBackRefused
	}
	if result == putBackDone || result == putBackFound {
		var onDisk func(string, managedMediaRow) bool
		if result == putBackDone {
			onDisk = func(aliasPath string, row managedMediaRow) bool {
				return restoredMediaRowMatchesDisk(ctx, root, backRel, aliasPath, row)
			}
		}
		if err := u.relistTrashedTx(ctx, item.SourcePath, library, kind, onDisk); err != nil {
			return "", err
		}
	}
	// A companion the record left out is still there, and stays.
	beside, err := os.ReadDir(filepath.Join(trashDir, managedTrashCompanionsName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if kept || slices.ContainsFunc(beside, func(file os.DirEntry) bool { return !isShareClientMetadata(file.Name()) }) {
		return "", nil
	}
	return trashDir, nil
}

func errTrashManifestMismatch(item opBatchPathItem) error {
	return ValidationError("managed trash manifest does not match the change to undo: " + item.SourcePath)
}

// checkOlderCompanions refuses companions of a batch that did not record them
// itself, unless each has a name that a companion of the trashed file can have.
func (u *batchUndo) checkOlderCompanions(ctx context.Context, item opBatchPathItem, library LibraryID, kind string, companions []managedTrashCompanion) error {
	if len(companions) == 0 {
		return nil
	}
	folders := u.store.newUnitFolders(u.tx, library, nil, nil, false)
	if err := folders.prepare(ctx); err != nil {
		return err
	}
	base := filepath.Base(item.SourcePath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	for _, c := range companions {
		_, ok := matchCompanionEntry(filepath.Base(c.OriginalPath), lowerName(base), lowerName(stem), 0, folders.rules, true)
		if !ok || stem == "" || kind != "file" {
			return errTrashManifestMismatch(item)
		}
	}
	return nil
}

// relistTrashedTx lists a file or folder that is back from the trash again, and
// reports one that the catalog still has as missing. onDisk tells which live rows
// there are of the files that came back; the other ones are stale. It is nil when
// the files were there before, so that every live row can be of one of them.
func (u *batchUndo) relistTrashedTx(ctx context.Context, back string, library LibraryID, kind string, onDisk func(string, managedMediaRow) bool) error {
	own, err := u.places.owner(library, back)
	if err != nil {
		return err
	}
	foldCase := u.store.managedPathFoldsCase(back)
	// A folder may also hold rows of files that were gone before.
	gone, args := `missing_at_ms IS NOT NULL`, []any(nil)
	if kind == "folder" {
		gone, args = `missing_at_ms = ?`, []any{timeToMillis(u.appliedAt)}
	}
	spellings := u.places.spellings(own)
	if onDisk != nil {
		if err := restoreManagedMediaAliasesTx(ctx, u.tx, spellings, kind, foldCase, u.appliedAt, u.now, onDisk); err != nil {
			return err
		}
	}
	unlisted := false
	for _, path := range spellings {
		if onDisk == nil {
			trashed, err := managedMediaRows(ctx, u.tx, path, kind, foldCase, `missing_at_ms = ?`, timeToMillis(u.appliedAt.UTC()))
			if err != nil {
				return err
			}
			if err := relistManagedMediaTx(ctx, u.tx, trashed); err != nil {
				return err
			}
		}
		listed, err := managedMediaPaths(ctx, u.tx, path, kind, foldCase)
		if err != nil {
			return err
		}
		media, err := mediaAtPathsTx(ctx, u.tx, listed)
		if err != nil {
			return err
		}
		u.updated = append(u.updated, media...)
		rows, err := managedMediaRows(ctx, u.tx, path, kind, foldCase, gone, args...)
		if err != nil {
			return err
		}
		unlisted = unlisted || slices.ContainsFunc(rows, func(row managedMediaRow) bool { return !slices.Contains(listed, row.path) })
	}
	if unlisted {
		u.report(back, undoUnlistedReason)
	}
	return nil
}

// undoWriteTags restores the tags of one file, or reports why it left them.
func (u *batchUndo) undoWriteTags(ctx context.Context, item opBatchPathItem) (restored bool, err error) {
	var state pathItemWriteTagsState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return false, err
	}
	// What became of one file later does not stop the undo of a bulk edit, which
	// is about the catalog first.
	joined := u.kind == opKindBulkEdit
	// Writing through a folder that was replaced would change another file.
	if _, refusal, err := u.place(state.LibraryID, item.SourcePath); joined && err == nil && refusal != nil {
		u.report(item.SourcePath, refusal.Error())
		return false, nil
	} else if err != nil || refusal != nil {
		return false, errors.Join(err, refusal)
	}
	for _, path := range []string{item.SourcePath, filepath.Join(filepath.Dir(item.SourcePath), filepath.Base(item.TargetPath))} {
		info, err := os.Lstat(path) //nolint:gosec // checked by place above.
		if errors.Is(err, os.ErrNotExist) || joined && err == nil && !info.Mode().IsRegular() {
			u.report(path, undoGoneReason)
			return false, nil
		}
	}
	written := u.journal.Len()
	kept, err := u.store.undoTagWrite(ctx, u.tx, item, state, &u.journal, u.now)
	if joined && errors.Is(err, errTagTargetChanged) || errors.Is(err, errSameContents) {
		reason := undoTagsChangedReason
		if errors.Is(err, errSameContents) {
			reason = errSameContents.Error()
		}
		u.report(item.SourcePath, reason)
		return false, u.journal.RollbackTo(written)
	}
	if len(kept) > 0 {
		u.report(item.SourcePath, undoTagsReason+strings.Join(kept, ", "))
	}
	return err == nil, err
}

// undoCoreMetadataTx puts back the title, year and summary a batch changed, and
// no other: an edit since of one it left alone is not part of this undo.
func (u *batchUndo) undoCoreMetadataTx(ctx context.Context, item opBatchPathItem) error {
	var state pathItemCoreMetadataState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil || state.MediaID == "" {
		return err
	}
	if state.Changed == nil {
		// An older journal has the values from before the batch, not the ones it
		// wrote, so nothing tells its value from a later edit.
		now, err := coreMetadataTx(ctx, u.tx, state.MediaID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err == nil && len(now.changedFrom(state)) > 0 {
			u.report(item.SourcePath, undoCoreReason)
		}
		return err
	}
	now, err := coreMetadataTx(ctx, u.tx, state.MediaID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	kept, err := undoFieldMarksTx(ctx, u.tx, state.MediaID, state.Marks, now.valueMark)
	if err != nil {
		return err
	}
	if len(kept) > 0 {
		u.report(item.SourcePath, undoHeldReason+strings.Join(kept, ", "))
	}
	for _, field := range state.Changed {
		if slices.Contains(kept, field) {
			continue
		}
		var err error
		switch field {
		case "title":
			_, err = u.tx.ExecContext(ctx, `UPDATE media SET title = ? WHERE id = ?`, state.Title, state.MediaID)
		case "year":
			_, err = u.tx.ExecContext(ctx, `UPDATE media SET year = ? WHERE id = ?`, state.Year, state.MediaID)
		case "summary":
			_, err = u.tx.ExecContext(ctx, `UPDATE media SET summary = ? WHERE id = ?`, state.Summary, state.MediaID)
		}
		if err != nil {
			return err
		}
	}
	if len(state.Changed)+len(state.Marks) > len(kept) {
		u.updated = append(u.updated, state.MediaID)
	}
	return nil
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

// itemStep is the place of a journaled move in its batch, or 0 where the
// journal does not say.
func itemStep(priorState string) (int, error) {
	var state struct {
		Step int `json:"step"`
	}
	err := json.Unmarshal([]byte(priorState), &state)
	return state.Step, err
}

// inLibrariesLeftTx drops the path items of Libraries purged since, as the Media
// purged with them are.
func inLibrariesLeftTx(ctx context.Context, tx *sql.Tx, items []opBatchPathItem) ([]opBatchPathItem, error) {
	left := make([]opBatchPathItem, 0, len(items))
	for _, item := range items {
		var state pathItemMoveState
		if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
			return nil, err
		}
		purged := false
		if state.LibraryID != "" {
			if err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM library WHERE id = ?)`, state.LibraryID).Scan(&purged); err != nil {
				return nil, err
			}
		}
		if !purged {
			left = append(left, item)
		}
	}
	return left, nil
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
			restored, err := u.undoWriteTags(ctx, item)
			if errors.Is(err, errEmbeddedTagUndoOff) {
				u.report(item.SourcePath, errEmbeddedTagUndoOff.Error())
				u.embeddedKept = true
				continue
			}
			if err != nil {
				return reverted, dirs, err
			}
			if !restored || u.kind == opKindBulkEdit {
				continue // a bulk edit counts its items
			}
		case "media-core":
			if err := u.undoCoreMetadataTx(ctx, item); err != nil {
				return reverted, dirs, err
			}
		case opNoMedia:
			u.report(item.SourcePath, undoNoMediaReason)
			continue
		case "read-tags":
		default:
			continue
		}
		reverted++
	}
	return reverted, dirs, nil
}
