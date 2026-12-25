package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Bulk metadata edit with the shared dry-run / batch-undo envelope (ADR-0009
// §6). A bulk edit replaces a fixed set of plugin-declared field values across
// many Media at once. The envelope has three verbs:
//
//   - BulkEditPreview — pure read: the full change-set (old→new per item) the
//     client previews before committing. No write, no journal.
//   - BulkEditApply — one batch = one journal row = one undo unit. Each item's
//     prior field values are snapshotted into op_batch_item before the new
//     values land, so UndoBatch can restore the exact prior state.
//   - UndoBatch (below) — replays the journal for any batch kind.
//
// Every read is reveal-and-Library filtered; an item naming a Media the caller
// cannot see is dropped from the change-set entirely (never an existence
// oracle), exactly like the rest of the contract.

// Op-batch kinds — the closed, shape-named vocabulary stored in op_batch.kind.
const (
	opKindBulkEdit = "bulk-edit"
	opKindOrganize = "organize"
	opKindMove     = "move"
	opKindMerge    = "merge"
	opKindAITagRun = "ai-enrichment"
)

// BulkEditChange is one Media's preview row: its identity plus the field values
// before and after the edit. Old holds only the fields the edit touches that
// already had a value; New is the effective new value for every edited field.
type BulkEditChange struct {
	MediaID   MediaID
	LibraryID LibraryID
	Title     string
	Old       []MediaField
	New       []MediaField
}

// BulkOpBatch is the result of an applied bulk operation: the batch id (the
// undo handle) and how many items it affected.
type BulkOpBatch struct {
	ID       string
	Kind     string
	Affected int
	// NotRestored lists what an undo could not put back. The rest of the batch
	// is undone.
	NotRestored []UndoProblem
}

// UndoProblem names a file an undo could not put back, and why.
type UndoProblem struct {
	Path   string
	Reason string
}

// bulkEditItemState is the per-item journal snapshot for a bulk edit. Edited
// names every field the edit touched; Fields holds the values those fields had
// before the edit (only the ones that existed). Undo clears every Edited name,
// then re-inserts the prior Fields — so a field the edit *created* (in Edited
// but absent from Fields) is removed, and a field it *changed* is restored.
type bulkEditItemState struct {
	Edited []string     `json:"edited"`
	Fields []MediaField `json:"fields"`
	// Marks is absent in an older journal, which restores values alone, or
	// values and Provenance.
	Marks []fieldMark `json:"marks,omitempty"`
	// Provenance is read only: a journal has either it or Marks.
	Provenance map[string]priorFieldProvenance `json:"provenance,omitempty"`
}

// priorFieldProvenance is one media_field_provenance row before an edit.
type priorFieldProvenance struct {
	Source      MutationSource `json:"source"`
	ParserOwned int            `json:"parserOwned,omitempty"`
}

// legacyMarksTx returns the marks of a journal that kept Provenance alone. What
// it did not keep counts as unchanged since the edit.
func (state bulkEditItemState) legacyMarksTx(ctx context.Context, tx *sql.Tx, id MediaID, held map[string]string) ([]fieldMark, error) {
	if state.Provenance == nil || state.Marks != nil {
		return state.Marks, nil
	}
	owners, err := fieldMarksTx(ctx, tx, []MediaID{id}, state.Edited)
	if err != nil {
		return nil, err
	}
	for name, now := range owners[id] {
		prior := state.Provenance[name]
		owners[id][name] = fieldMark{Source: prior.Source, ParserOwned: prior.ParserOwned, Identified: now.Identified}
	}
	return journalMarks(owners[id], state.Edited, MutationSourceManual, func(name string) string { return held[name] }), nil
}

const encryptedBulkEditError = "bulk editing is unavailable for encrypted media"

func rejectEncryptedBulkEditTargets(ctx context.Context, q queryRower, visible map[MediaID]Media) error {
	checked := make(map[LibraryID]bool)
	for _, media := range visible {
		if checked[media.LibraryID] {
			continue
		}
		if err := rejectEncryptedBulkEditLibrary(ctx, q, media.LibraryID); err != nil {
			return err
		}
		checked[media.LibraryID] = true
	}
	return nil
}

func rejectEncryptedBulkEditLibrary(ctx context.Context, q queryRower, id LibraryID) error {
	var encrypted bool
	if err := q.QueryRowContext(ctx, `SELECT encrypted FROM library WHERE id = ?`, id).Scan(&encrypted); err != nil {
		return err
	}
	if encrypted {
		return ValidationError(encryptedBulkEditError)
	}
	return nil
}

// BulkEditPreview returns the change-set a bulk edit WOULD produce over the
// given Media (ADR-0009 §6 dry-run). Media outside the caller's scope are
// dropped silently; the result preserves the input order of the visible ones.
func (s *Store) BulkEditPreview(ctx context.Context, ids []MediaID, fields []MediaField, filter LibraryFilter) ([]BulkEditChange, error) {
	if err := validateMediaFields(fields); err != nil {
		return nil, ValidationError(err.Error())
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	visible, err := s.visibleMediaBatchSQL(ctx, ids, filter)
	if err != nil {
		return nil, err
	}
	if err := rejectEncryptedBulkEditTargets(ctx, s.catalogR, visible); err != nil {
		return nil, err
	}
	edited := fieldNameSet(fields)
	changes := make([]BulkEditChange, 0, len(ids))
	seen := map[MediaID]bool{}
	for _, id := range ids {
		media, ok := visible[id]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		current, err := s.mediaFieldsSQL(ctx, id)
		if err != nil {
			return nil, err
		}
		old := make([]MediaField, 0, len(fields))
		for _, f := range current {
			if edited[f.Name] {
				old = append(old, f)
			}
		}
		changes = append(changes, BulkEditChange{
			MediaID:   media.ID,
			LibraryID: media.LibraryID,
			Title:     media.Title,
			Old:       old,
			New:       fields,
		})
	}
	return changes, nil
}

// BulkEditApply commits a bulk edit as one undo-able batch. For each visible
// Media it snapshots the prior values of the edited fields into the journal,
// then upserts the new values (UpsertMediaFields semantics: only the named
// fields change). Returns the batch id (the undo handle) and the affected
// count. An empty visible set writes no batch and reports zero affected.
func (s *Store) BulkEditApply(ctx context.Context, ids []MediaID, fields []MediaField, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	return s.bulkEditApply(ctx, ids, fields, filter, now, false)
}

// BulkEditApplyAll requires every admitted Media ID to remain visible in the
// write transaction. If any target is unavailable, the whole edit is refused.
func (s *Store) BulkEditApplyAll(ctx context.Context, ids []MediaID, fields []MediaField, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	return s.bulkEditApply(ctx, ids, fields, filter, now, true)
}

func (s *Store) bulkEditApply(ctx context.Context, ids []MediaID, fields []MediaField, filter LibraryFilter, now time.Time, requireAll bool) (BulkOpBatch, error) {
	if err := validateMediaFields(fields); err != nil {
		return BulkOpBatch{}, ValidationError(err.Error())
	}
	if len(fields) == 0 {
		return BulkOpBatch{}, ValidationError("bulk edit requires at least one field")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BulkOpBatch{}, err
	}
	var preliminary map[MediaID]Media
	if !requireAll {
		var err error
		preliminary, err = s.visibleMediaBatchSQL(ctx, ids, filter)
		if err != nil {
			return BulkOpBatch{}, err
		}
	}
	editedNames := make([]string, 0, len(fields))
	for _, f := range fields {
		editedNames = append(editedNames, f.Name)
	}
	editIDs := make([]MediaID, 0, len(ids))
	seen := map[MediaID]bool{}
	for _, id := range ids {
		if _, visible := preliminary[id]; seen[id] || (!requireAll && !visible) {
			continue
		}
		seen[id] = true
		editIDs = append(editIDs, id)
	}
	if len(editIDs) == 0 {
		return BulkOpBatch{ID: "", Kind: opKindBulkEdit, Affected: 0}, nil
	}

	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return BulkOpBatch{}, err
	}
	defer tx.Rollback()

	live, err := s.liveLibraryWriteFilter(ctx, tx, filter)
	if err != nil {
		return BulkOpBatch{}, err
	}
	readers := mediaReaders{catalog: tx, encrypted: s.encryptedMediaReaderLocked}
	visible, err := visibleLibraryWriteMedia(ctx, readers, editIDs, filter, live)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if len(visible) != len(editIDs) {
		return BulkOpBatch{}, errPlaneMediaNotFound
	}
	if err := rejectEncryptedBulkEditTargets(ctx, tx, visible); err != nil {
		return BulkOpBatch{}, err
	}

	batchID, err := newBatchID()
	if err != nil {
		return BulkOpBatch{}, err
	}
	// The batch parent must precede its items (op_batch_item.batch_id FK).
	if err := insertBatchTx(ctx, tx, batchID, opKindBulkEdit, now); err != nil {
		return BulkOpBatch{}, err
	}

	// Snapshot every target's prior values for the edited fields with set-based
	// reads chunked by ID — a handful of queries
	// instead of one query per field table per Media.
	prior, err := mediaFieldsBatchByNamesTx(ctx, tx, editIDs, editedNames)
	if err != nil {
		return BulkOpBatch{}, err
	}
	owners, err := fieldMarksTx(ctx, tx, editIDs, editedNames)
	if err != nil {
		return BulkOpBatch{}, err
	}
	wrote := fieldValueMarks(fields)
	items := make([]batchItemInsert, len(editIDs))
	for i, id := range editIDs {
		marks := journalMarks(owners[id], editedNames, MutationSourceManual, func(name string) string { return wrote[name] })
		state, err := json.Marshal(bulkEditItemState{Edited: editedNames, Fields: prior[id], Marks: marks})
		if err != nil {
			return BulkOpBatch{}, err
		}
		items[i] = batchItemInsert{Seq: i, MediaID: id, PriorState: state}
	}
	if err := appendBatchItemsTx(ctx, tx, batchID, items); err != nil {
		return BulkOpBatch{}, err
	}

	// Apply the new values with set-based statements chunked by ID
	//: every target shares the same new field values,
	// so the write collapses to a few statements per 500-ID chunk regardless
	// of how many Media are being edited, instead of one DELETE per field per
	// table plus one INSERT per field for every single Media.
	if err := upsertMediaFieldsBatchTx(ctx, tx, editIDs, fields); err != nil {
		return BulkOpBatch{}, err
	}

	if err := s.commitLibraryWrite(tx, live); err != nil {
		return BulkOpBatch{}, err
	}
	// Emit a realtime media.updated per edited Media AFTER the catalog tx
	// committed (cross-DB ordering: see appendMediaEventLocked), batched with
	// one multi-row INSERT per chunk instead of one
	// events-writer statement per Media. A failed outbox append must not fail
	// the edit — the values are already persisted; the worst case is a missed
	// live push the next read reconciles.
	if eventErr := s.appendMediaEventsLocked(ctx, MediaEventUpdated, editIDs, nil, now); eventErr != nil {
		slog.Warn("media outbox events append failed", "kind", MediaEventUpdated, "count", len(editIDs), "error", eventErr)
	}
	return BulkOpBatch{ID: batchID, Kind: opKindBulkEdit, Affected: len(editIDs)}, nil
}

// UndoBatch reverses an applied batch (ADR-0009 §6: one batch = one undo unit).
// It replays each item's journaled prior state — restoring field values for a
// bulk edit, the prior file path for an organize/move, or the trashed flag for
// a merge — then marks the batch undone so it can never be undone twice. The
// batch's items must reach Media the caller can still see under the live scope
// resolved inside the write transaction: a purged Media is skipped, and one that
// exists but is hidden by its Library, Reveal or certification ceiling refuses
// the whole undo, leaving the journal pending for an authorized retry.
func (s *Store) UndoBatch(ctx context.Context, batchID string, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	if batchID == "" {
		return BulkOpBatch{}, ValidationError("batch id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return BulkOpBatch{}, err
	}

	var kind string
	var undoneAt, appliedAt int64
	err := s.catalogR.QueryRowContext(ctx,
		`SELECT kind, undone_at_ms, created_at_ms FROM op_batch WHERE id = ?`, batchID).Scan(&kind, &undoneAt, &appliedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return BulkOpBatch{}, ValidationError("batch not found")
	}
	if err != nil {
		return BulkOpBatch{}, err
	}
	if undoneAt != 0 {
		return BulkOpBatch{}, ValidationError("batch already undone")
	}

	// Entity-merge batches journal their item in the entity arm of the journal
	// (op_batch_entity_item), keyed by entity not Media, so they take a separate
	// replay path; every other kind reads the Media arm (op_batch_item).
	if kind == opKindMergeEntity {
		return s.undoEntityMergeBatch(ctx, batchID, filter, now)
	}
	// A version merge moves a file between Media and restores the survivor's
	// labels and facts, so it replays its own journal entries (CORE-2490).
	if kind == opKindMergeVersion {
		return s.undoVersionMergeBatch(ctx, batchID, filter, now)
	}
	// A Part edit (combine, split, reorder) replays its file slots and Media
	// rows from its own journal (CORE-3137).
	if kind == opKindCombineMedia || kind == opKindSplitMedia || kind == opKindReorderParts {
		return s.undoPartEditBatch(ctx, batchID, kind, filter, now)
	}
	// A scan's motion pairing (CORE-4203) is undone by splitting the motion
	// Part out, not by replaying a batch.
	if kind == opKindPairMotionPart {
		return BulkOpBatch{}, ValidationError("a motion Part pairing cannot be undone as a batch")
	}
	// Nor is a scan's still Version grouping (CORE-4204).
	if kind == opKindGroupStillVersion {
		return BulkOpBatch{}, ValidationError("a still Version grouping cannot be undone as a batch")
	}
	// A scan regroup (CORE-3092) follows the files on disk; the next scan
	// would only regroup them again.
	if kind == opKindRegroupParts {
		return BulkOpBatch{}, ValidationError("a scan regroup cannot be undone as a batch")
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return BulkOpBatch{}, err
	}
	defer tx.Rollback()

	if err := claimUndoBatchTx(ctx, tx, batchID, now); err != nil {
		return BulkOpBatch{}, err
	}
	live, err := s.liveLibraryWriteFilter(ctx, tx, filter)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if kind == opKindBulkEdit {
		ids, err := batchItemMediaIDs(ctx, tx, batchID)
		if err != nil {
			return BulkOpBatch{}, err
		}
		readers := mediaReaders{catalog: tx, encrypted: s.encryptedMediaReaderLocked}
		visible, err := visibleMediaBatch(ctx, readers, ids, live)
		if err != nil {
			return BulkOpBatch{}, err
		}
		if err := rejectEncryptedBulkEditTargets(ctx, tx, visible); err != nil {
			return BulkOpBatch{}, err
		}
	}

	items, err := batchItems(ctx, tx, batchID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	pathItems, err := batchPathItemsTx(ctx, tx, batchID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if kind == opKindBulkEdit {
		if pathItems, err = inLibrariesLeftTx(ctx, tx, pathItems); err != nil {
			return BulkOpBatch{}, err
		}
	}
	if err := s.verifyPathItemsScopeTx(ctx, pathItems, filter, live); err != nil {
		return BulkOpBatch{}, err
	}
	if err := s.refuseUndoOfHiddenTx(ctx, tx, pathItems, writePolicies(filter, live)); err != nil {
		return BulkOpBatch{}, err
	}
	// Check every item before replaying any, so a hidden item refuses the
	// undo before a file move or a resurrection runs.
	eligible := items[:0]
	movesFiles := kind == opKindMove || kind == opKindFileRename || kind == opKindOrganize
	allItems := slices.Clone(items) // eligible reuses items.
	for _, item := range items {
		if movesFiles {
			var state fileMoveItemState
			if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
				return BulkOpBatch{}, err
			}
			if err := s.verifyMoveScope(ctx, state.SourceLibraryID, state.TargetLibraryID, filter, live); err != nil {
				return BulkOpBatch{}, err
			}
		}
		ok, err := undoMediaTargetTx(ctx, tx, item.MediaID, filter, live)
		if err != nil {
			return BulkOpBatch{}, err
		}
		if ok {
			eligible = append(eligible, item)
		}
	}

	var createdUndoDirs []string
	undo, err := s.newBatchUndo(ctx, tx, now)
	if err != nil {
		return BulkOpBatch{}, err
	}
	undo.kind, undo.appliedAt = kind, millisToTime(appliedAt)
	fail := func(err error) (BulkOpBatch, error) {
		err = undo.rollback(err)
		for i := len(createdUndoDirs) - 1; i >= 0; i-- {
			if pRoot, oErr := openManagedDir(filepath.Dir(createdUndoDirs[i])); oErr == nil {
				_ = pRoot.Remove(filepath.Base(createdUndoDirs[i]))
				_ = pRoot.Close()
			}
		}
		return BulkOpBatch{}, err
	}
	var moved []opBatchItem
	if movesFiles {
		moved = eligible
		if err := undo.collectLists(allItems, pathItems); err != nil {
			return BulkOpBatch{}, err
		}
	}
	if err := undo.checkDrives(moved, pathItems); err != nil {
		return BulkOpBatch{}, err
	}

	reverted := 0
	// Recreate any pruned empty directories before moving files back.
	if len(pathItems) > 0 {
		n, dirs, err := undo.undoPathItemsTx(ctx, pathItems, true)
		createdUndoDirs = dirs
		if err != nil {
			return fail(err)
		}
		reverted += n
	}
	// Realtime events to emit per reverted item, AFTER the catalog tx commits
	// (see the emit loop below). A field/path-state undo (bulk edit, organize,
	// move) restores prior values on a still-present Media → media.updated. A
	// merge undo that resurrects a trashed loser re-adds it to the catalog →
	// media.created, mirroring RestoreMedia.
	type mediaEvent struct {
		kind string
		id   MediaID
	}
	var events []mediaEvent
	var trashDirsToRemove []string
	// undoPaths replays the path items that came after a step, last first.
	left := slices.DeleteFunc(slices.Clone(pathItems), func(item opBatchPathItem) bool { return item.Op == "rmdir" })
	undoPaths := func(after int) error {
		for len(left) > 0 {
			last := left[len(left)-1:]
			step, err := itemStep(last[0].PriorState)
			if err != nil {
				return err
			}
			if step <= after {
				return nil
			}
			n, dirs, err := undo.undoPathItemsTx(ctx, last, false)
			if err != nil {
				return err
			}
			reverted += n
			trashDirsToRemove = append(trashDirsToRemove, dirs...)
			left = left[:len(left)-1]
		}
		return nil
	}
	if movesFiles || kind == string(FilePlanReadTags) {
		// A later item may start from what an earlier one left.
		slices.Reverse(eligible)
	}
	for _, item := range eligible {
		if movesFiles {
			step, err := itemStep(item.PriorState)
			if err == nil {
				err = undoPaths(max(step, 0))
			}
			if err != nil {
				return fail(err)
			}
		}
		libraryID, err := visibleMediaTx(ctx, tx, item.MediaID, live)
		if err != nil {
			return fail(err)
		}
		switch kind {
		case opKindBulkEdit:
			// Undo may restore fields on a trashed shared row. The live
			// precheck above excludes those rows.
			if err := rejectEncryptedBulkEditLibrary(ctx, tx, libraryID); err != nil {
				return fail(err)
			}
			if err := undo.undoBulkEditItemTx(ctx, item); err != nil {
				return fail(err)
			}
			events = append(events, mediaEvent{MediaEventUpdated, item.MediaID})
		case opKindOrganize, opKindMove, opKindFileRename:
			if err := undo.undoFileMoveTx(ctx, item, libraryID); err != nil {
				return fail(err)
			}
			events = append(events, mediaEvent{MediaEventUpdated, item.MediaID})
		case opKindMerge:
			resurrected, err := undoMergeItemTx(ctx, tx, item, now)
			if err != nil {
				return fail(err)
			}
			// Only a loser the merge actually soft-deleted comes back; one that
			// wasn't trashed is a no-op and emits nothing.
			if resurrected {
				events = append(events, mediaEvent{MediaEventCreated, item.MediaID})
			}
		case opKindAITagRun:
			if err := undoEnrichmentRunItemTx(ctx, tx, item, batchID, now); err != nil {
				return fail(err)
			}
			events = append(events, mediaEvent{MediaEventUpdated, item.MediaID})
		case string(FilePlanReadTags):
			if err := undo.undoBulkEditItemTx(ctx, item); err != nil {
				return fail(err)
			}
			events = append(events, mediaEvent{MediaEventUpdated, item.MediaID})
		case opKindFileTrash, opKindFileHygiene, opKindFileWriteTags:
			// Handled via op_batch_path_item below.
		default:
			return fail(ValidationError("unknown batch kind"))
		}
		reverted++
	}
	// Replay the rest (renames, moves, trashed files) after media moves have
	// vacated any colliding targets.
	if err := undoPaths(-1); err != nil {
		return fail(err)
	}
	if err := undo.restoreLists(); err != nil {
		return fail(err)
	}
	if undo.embeddedKept && reverted == 0 && kind == opKindFileWriteTags {
		return fail(errEmbeddedTagUndoOff) // The batch stays available.
	}
	if err := undo.refuseSplitTx(ctx); err != nil {
		return fail(err)
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return fail(err)
	}
	if err := undo.journal.Finish(true); err != nil {
		slog.Error("clean up committed tag undo", "batch", batchID, "error", err)
	}
	for _, td := range trashDirsToRemove {
		_ = os.RemoveAll(td)
	}
	// Emit the realtime events AFTER the catalog tx committed (cross-DB ordering:
	// see appendMediaEventLocked), still holding s.mu and past guardLocked, exactly
	// like BulkEditApply / MergeApply / RestoreMedia. A failed outbox append must
	// not fail the undo — the state is already persisted; the next read reconciles.
	announced := map[mediaEvent]bool{}
	for _, id := range undo.updated {
		events = append(events, mediaEvent{MediaEventUpdated, id})
	}
	for _, ev := range events {
		if announced[ev] {
			continue
		}
		announced[ev] = true
		if eventErr := s.appendMediaEventLocked(ctx, ev.kind, ev.id, nil, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", ev.kind, "media", ev.id, "error", eventErr)
		}
	}
	return BulkOpBatch{ID: batchID, Kind: kind, Affected: reverted, NotRestored: undo.problems}, nil
}

// undoBulkEditItemTx restores one bulk-edit item's prior field values. Every
// field the edit touched is cleared first (so a field the edit *created* — in
// Edited but with no prior value — is removed, not left at the new value), then
// the prior values are re-inserted (restoring a field the edit *changed*). A
// field a person locked or changed since stays as it is.
func (u *batchUndo) undoBulkEditItemTx(ctx context.Context, item opBatchItem) error {
	tx := u.tx
	var state bulkEditItemState
	if err := json.Unmarshal([]byte(item.PriorState), &state); err != nil {
		return err
	}
	current, err := mediaFieldsTx(ctx, tx, item.MediaID)
	if err != nil {
		return err
	}
	held := fieldValueMarks(current)
	marks, err := state.legacyMarksTx(ctx, tx, item.MediaID, held)
	if err != nil {
		return err
	}
	kept, err := undoFieldMarksTx(ctx, tx, item.MediaID, marks, func(name string) string { return held[name] })
	if err != nil {
		return err
	}
	if len(kept) > 0 {
		u.report(string(item.MediaID), undoHeldReason+strings.Join(kept, ", "))
	}
	edited := map[string]bool{}
	for _, name := range state.Edited {
		if slices.Contains(kept, name) {
			continue
		}
		edited[name] = true
		for _, table := range mediaFieldTables {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE media_id = ? AND field = ?`, item.MediaID, name); err != nil {
				return err
			}
		}
	}
	for _, field := range current {
		if edited[field.Name] {
			if err := rejectMediaFieldValueTx(ctx, tx, item.MediaID, field); err != nil {
				return err
			}
		}
	}
	return insertMediaFields(ctx, tx, item.MediaID,
		slices.DeleteFunc(state.Fields, func(f MediaField) bool { return slices.Contains(kept, f.Name) }))
}

// ---- shared journal helpers (used by bulk_edit.go and file_operations.go) ----

// opBatchItem is one journal row read back for undo.
type opBatchItem struct {
	Seq        int
	MediaID    MediaID
	PriorState string
}

func newBatchID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "batch-" + hex.EncodeToString(raw[:]), nil
}

func insertBatchTx(ctx context.Context, tx *sql.Tx, id, kind string, now time.Time) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO op_batch(id, kind, created_at_ms) VALUES (?, ?, ?)`,
		id, kind, timeToMillis(now.UTC()))
	return err
}

func appendBatchItemTx(ctx context.Context, tx *sql.Tx, batchID string, seq int, mediaID MediaID, priorState []byte) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO op_batch_item(batch_id, seq, media_id, prior_state) VALUES (?, ?, ?, ?)`,
		batchID, seq, mediaID, string(priorState))
	return err
}

func batchItems(ctx context.Context, db rowsQueryer, batchID string) ([]opBatchItem, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT seq, media_id, prior_state FROM op_batch_item WHERE batch_id = ? ORDER BY seq`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []opBatchItem
	for rows.Next() {
		var item opBatchItem
		if err := rows.Scan(&item.Seq, &item.MediaID, &item.PriorState); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func batchItemMediaIDs(ctx context.Context, db rowsQueryer, batchID string) ([]MediaID, error) {
	rows, err := db.QueryContext(ctx, `SELECT media_id FROM op_batch_item WHERE batch_id = ?`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []MediaID
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func fieldNameSet(fields []MediaField) map[string]bool {
	names := make(map[string]bool, len(fields))
	for _, f := range fields {
		names[f.Name] = true
	}
	return names
}

// errMediaNotVisible marks a Media that exists but is outside the caller's
// scope at undo time — undo skips it rather than failing the whole batch.
var errMediaNotVisible = errors.New("media not visible")

// visibleMediaTx confirms a Media is visible to the filter, inside a write
// transaction. Returns errMediaNotVisible for an out-of-scope or missing item.
func visibleMediaTx(ctx context.Context, tx *sql.Tx, id MediaID, filter LibraryFilter) (LibraryID, error) {
	var libraryID LibraryID
	var restricted int
	err := tx.QueryRowContext(ctx, `
		SELECT m.library_id, l.is_restricted
		FROM media m JOIN library l ON l.id = m.library_id
		WHERE m.id = ?
	`, id).Scan(&libraryID, &restricted)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errMediaNotVisible
	}
	if err != nil {
		return "", err
	}
	if !libraryVisible(Library{ID: libraryID, IsRestricted: restricted != 0}, filter) {
		return "", errMediaNotVisible
	}
	return libraryID, nil
}

// mediaFieldsTx loads a Media's declared field values inside a transaction (the
// read-side twin of mediaFieldsSQL, used so apply snapshots the values it is
// about to overwrite within the same transaction).
func mediaFieldsTx(ctx context.Context, tx rowsQueryer, id MediaID) ([]MediaField, error) {
	fields := []MediaField{}
	for _, table := range mediaFieldTables {
		column := "value"
		if table == "media_field_date" {
			column = "value_ms"
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT field, field_type, `+column+` FROM `+table+` WHERE media_id = ?`, id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var field MediaField
			switch table {
			case "media_field_text":
				err = rows.Scan(&field.Name, &field.Type, &field.Text)
			case "media_field_real":
				err = rows.Scan(&field.Name, &field.Type, &field.Number)
			case "media_field_int":
				var value int64
				if err = rows.Scan(&field.Name, &field.Type, &value); err == nil {
					field.Flag = value != 0
				}
			case "media_field_date":
				var millis int64
				if err = rows.Scan(&field.Name, &field.Type, &millis); err == nil {
					field.Date = millisToDate(millis)
				}
			}
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			fields = append(fields, field)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return fields, nil
}

// bulkWriteChunkSize bounds every batched bulk-edit and collection-mutation
// statement (this file and collections.go) to one query/exec per this many
// Media, matching the chunk size visibleMediaBatchSQL
// already uses for the same IN-clause-size reason: statement count grows with
// ceil(selection size / chunk), not 1:1 with the selection size.
const bulkWriteChunkSize = 500

// mediaFieldsBatchByNamesTx loads the current values of the named fields for
// many Media at once, batched by ID: 4 queries per
// chunk (one per field table) instead of 4 queries per Media. Used by
// BulkEditApply to snapshot every target's prior state for the undo journal.
func mediaFieldsBatchByNamesTx(ctx context.Context, tx *sql.Tx, ids []MediaID, names []string) (map[MediaID][]MediaField, error) {
	prior := make(map[MediaID][]MediaField, len(ids))
	for _, id := range ids {
		prior[id] = []MediaField{}
	}
	if len(ids) == 0 || len(names) == 0 {
		return prior, nil
	}
	namePlaceholders := make([]string, len(names))
	nameArgs := make([]any, len(names))
	for i, name := range names {
		namePlaceholders[i] = "?"
		nameArgs[i] = name
	}
	nameClause := " AND field IN (" + strings.Join(namePlaceholders, ", ") + ")"
	for start := 0; start < len(ids); start += bulkWriteChunkSize {
		chunk := ids[start:min(start+bulkWriteChunkSize, len(ids))]
		idPlaceholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+len(names))
		for i, id := range chunk {
			idPlaceholders[i] = "?"
			args = append(args, id)
		}
		args = append(args, nameArgs...)
		idClause := "media_id IN (" + strings.Join(idPlaceholders, ", ") + ")"
		for _, table := range mediaFieldTables {
			column := "value"
			if table == "media_field_date" {
				column = "value_ms"
			}
			//nolint:gosec // G202: table/column come from mediaFieldTables' closed enum + a literal switch; clauses are joined "?" placeholders, all values bound via args.
			rows, err := tx.QueryContext(ctx, `
				SELECT media_id, field, field_type, `+column+` FROM `+table+`
				WHERE `+idClause+nameClause, args...)
			if err != nil {
				return nil, err
			}
			if err := scanMediaFieldsBatch(rows, table, prior); err != nil {
				return nil, err
			}
		}
	}
	return prior, nil
}

// scanMediaFieldsBatch reads one field table's rows into the per-Media prior
// map, mirroring mediaFieldsTx's per-table scan shape but keyed by media_id.
func scanMediaFieldsBatch(rows *sql.Rows, table string, dst map[MediaID][]MediaField) error {
	defer rows.Close()
	for rows.Next() {
		var id MediaID
		var field MediaField
		var err error
		switch table {
		case "media_field_text":
			err = rows.Scan(&id, &field.Name, &field.Type, &field.Text)
		case "media_field_real":
			err = rows.Scan(&id, &field.Name, &field.Type, &field.Number)
		case "media_field_int":
			var value int64
			if err = rows.Scan(&id, &field.Name, &field.Type, &value); err == nil {
				field.Flag = value != 0
			}
		case "media_field_date":
			var millis int64
			if err = rows.Scan(&id, &field.Name, &field.Type, &millis); err == nil {
				field.Date = millisToDate(millis)
			}
		}
		if err != nil {
			return err
		}
		dst[id] = append(dst[id], field)
	}
	return rows.Err()
}

// batchItemInsert is one pending op_batch_item row for appendBatchItemsTx.
type batchItemInsert struct {
	Seq        int
	MediaID    MediaID
	PriorState []byte
}

// appendBatchItemsTx journals many batch items with one multi-row INSERT per
// chunk instead of one INSERT per item.
func appendBatchItemsTx(ctx context.Context, tx *sql.Tx, batchID string, items []batchItemInsert) error {
	for start := 0; start < len(items); start += bulkWriteChunkSize {
		chunk := items[start:min(start+bulkWriteChunkSize, len(items))]
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)*4)
		for i, item := range chunk {
			placeholders[i] = "(?, ?, ?, ?)"
			args = append(args, batchID, item.Seq, item.MediaID, string(item.PriorState))
		}
		//nolint:gosec // G202: the concatenation is only joined literal "(?, ?, ?, ?)" placeholder groups; all values bound via args.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO op_batch_item(batch_id, seq, media_id, prior_state) VALUES `+strings.Join(placeholders, ", "),
			args...); err != nil {
			return err
		}
	}
	return nil
}

// upsertMediaFieldsBatchTx is the batched form of the old upsertMediaFieldsTx:
// it replaces the same field values across many Media with set-based
// statements chunked by ID, instead of one DELETE per
// field per table and one INSERT per field for every single Media. A bulk
// edit applies identical new values to every target, so each field becomes
// one multi-row DELETE/INSERT per chunk regardless of selection size. Every
// edited field auto-locks at the manual tier — a re-identify / scheduled
// re-match cannot overwrite it; manual is the top precedence,
// so the write always lands.
func upsertMediaFieldsBatchTx(ctx context.Context, tx *sql.Tx, ids []MediaID, fields []MediaField) error {
	if len(ids) == 0 {
		return nil
	}
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
	}
	for start := 0; start < len(ids); start += bulkWriteChunkSize {
		chunk := ids[start:min(start+bulkWriteChunkSize, len(ids))]
		if err := clearMediaFieldsBatchTx(ctx, tx, chunk, names); err != nil {
			return err
		}
		if err := recordFieldProvenanceBatchTx(ctx, tx, chunk, names, MutationSourceManual); err != nil {
			return err
		}
		if err := insertMediaFieldsBatchTx(ctx, tx, chunk, fields); err != nil {
			return err
		}
	}
	return nil
}

// clearMediaFieldsBatchTx defensively clears the named fields from all 4
// typed tables for a chunk of Media (a field's type may have changed since it
// was last written) — one DELETE per table for the whole chunk instead of one
// DELETE per field per table per Media.
func clearMediaFieldsBatchTx(ctx context.Context, tx *sql.Tx, ids []MediaID, names []string) error {
	idPlaceholders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+len(names))
	for i, id := range ids {
		idPlaceholders[i] = "?"
		args = append(args, id)
	}
	namePlaceholders := make([]string, len(names))
	for i, name := range names {
		namePlaceholders[i] = "?"
		args = append(args, name)
	}
	where := ` WHERE media_id IN (` + strings.Join(idPlaceholders, ", ") + `) AND field IN (` + strings.Join(namePlaceholders, ", ") + `)`
	for _, table := range mediaFieldTables {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+where, args...); err != nil { //nolint:gosec // G202: table from mediaFieldTables' closed enum; where is joined "?" placeholders, all values bound via args.
			return err
		}
	}
	return nil
}

// recordFieldProvenanceBatchTx is the batched form of recordFieldProvenanceTx:
// one upsert per field covering a whole chunk of Media, instead of one upsert
// per (Media, field) pair. Every target in a bulk edit shares the same write
// source, so the precedence comparison embeds one literal rank (not
// user-controlled — it comes from metadataSourceRank, the package's own
// closed enum) shared by the whole statement instead of a bound parameter.
func recordFieldProvenanceBatchTx(ctx context.Context, tx *sql.Tx, ids []MediaID, names []string, source MutationSource) error {
	if len(ids) == 0 || len(names) == 0 {
		return nil
	}
	rank := strconv.Itoa(metadataSourceRank(source))
	rowPlaceholders := make([]string, len(ids))
	for i := range ids {
		rowPlaceholders[i] = "(?, ?, ?)"
	}
	values := strings.Join(rowPlaceholders, ", ")
	for _, name := range names {
		args := make([]any, 0, len(ids)*3)
		for _, id := range ids {
			args = append(args, id, name, string(source))
		}
		//nolint:gosec // G202: rank is an integer literal from metadataSourceRank's closed enum, sourceRankValues renders that same package-owned enum, values is joined "(?, ?, ?)" placeholders; all values bound via args.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO media_field_provenance(media_id, field, source) VALUES `+values+`
			ON CONFLICT(media_id, field) DO UPDATE SET source = excluded.source, parser_owned = 0
			WHERE `+rank+` >= (SELECT rank FROM (`+sourceRankValues()+`) WHERE src = media_field_provenance.source)
		`, args...); err != nil {
			return err
		}
	}
	return nil
}

// insertMediaFieldsBatchTx is the batched form of insertMediaFields: every
// target Media in a bulk edit gets the same new field values, so each field
// becomes one multi-row INSERT across the whole chunk instead of one INSERT
// per Media.
func insertMediaFieldsBatchTx(ctx context.Context, tx *sql.Tx, ids []MediaID, fields []MediaField) error {
	if len(ids) == 0 {
		return nil
	}
	rowPlaceholders := make([]string, len(ids))
	for i := range ids {
		rowPlaceholders[i] = "(?, ?, ?, ?)"
	}
	values := strings.Join(rowPlaceholders, ", ")
	for _, field := range fields {
		var table string
		var value any
		switch field.Type {
		case EntityFieldText, EntityFieldURL:
			table, value = "media_field_text", field.Text
		case EntityFieldNumber:
			table, value = "media_field_real", field.Number
		case EntityFieldFlag:
			table, value = "media_field_int", boolToInt(field.Flag)
		case EntityFieldDate:
			table, value = "media_field_date", dateToMillis(field.Date)
		}
		column := "value"
		if table == "media_field_date" {
			column = "value_ms"
		}
		args := make([]any, 0, len(ids)*4)
		for _, id := range ids {
			args = append(args, id, field.Name, field.Type, value)
		}
		//nolint:gosec // G202: table/column come from mediaFieldTables' closed enum + a literal switch; values is joined placeholder groups, all values bound via args.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO `+table+`(media_id, field, field_type, `+column+`) VALUES `+values,
			args...); err != nil {
			return err
		}
	}
	return nil
}
