package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strings"
	"time"
)

// Per-item batch field edit (CORE-3135, assign-media design §6 NEW-AM11).
// BulkEditApply writes one set of values to every selected Media; a batch edit
// carries its own values per Media (a songbook tidy sets a different title and
// artist on each row). It shares the bulk-edit envelope: the preview is a pure
// read returning every item's old→new diff, the apply is one op_batch of kind
// bulk-edit (so UndoBatch reverses it), and every value lands at the manual
// tier, which locks the field against identification, refresh and rescans.
//
// Unlike a bulk edit, a batch edit fails per item: a Media the caller cannot
// see, an encrypted Library or an invalid value refuses that item only, and the
// rest of the batch still applies.

// MaxBatchEditItems bounds one batch edit's Media count.
const MaxBatchEditItems = 500

// Per-item problem codes a batch edit reports. They are stable wire values a
// client maps to its own copy.
const (
	BatchEditProblemUnknownMedia = "unknown-media"
	BatchEditProblemEncrypted    = "encrypted"
	BatchEditProblemInvalidValue = "invalid-value"
)

// batchEditTitleField is the built-in title's name in a batch edit's diff.
const batchEditTitleField = "title"

// BatchEditItem is one Media's values in a batch edit: an optional built-in
// title and any plugin-declared field values. The caller has already checked
// the fields against the item's plugin declaration.
type BatchEditItem struct {
	MediaID MediaID
	Title   *string
	Fields  []MediaField
}

// BatchEditOutcome is one item's diff (preview) or result (apply). Old holds
// the edited fields' current values (the built-in title first, as a text field
// named "title"); New holds the values the edit writes. A non-empty Problem
// means the item was refused and nothing was written for it.
type BatchEditOutcome struct {
	MediaID   MediaID
	LibraryID LibraryID
	Title     string
	Old       []MediaField
	New       []MediaField
	Problem   string
}

func (item BatchEditItem) fieldNames() []string {
	names := make([]string, len(item.Fields))
	for i, f := range item.Fields {
		names[i] = f.Name
	}
	return names
}

func (item BatchEditItem) newValues() []MediaField {
	out := make([]MediaField, 0, len(item.Fields)+1)
	if item.Title != nil {
		out = append(out, MediaField{Name: batchEditTitleField, Type: EntityFieldText, Text: strings.TrimSpace(*item.Title)})
	}
	return append(out, item.Fields...)
}

func (item BatchEditItem) valid() bool {
	if item.Title == nil && len(item.Fields) == 0 {
		return false
	}
	if item.Title != nil && strings.TrimSpace(*item.Title) == "" {
		return false
	}
	return validateMediaFields(item.Fields) == nil
}

// batchEditOutcomes checks each item against the visible set and the Library
// encryption state. It returns one outcome per item in input order and the
// indexes of the items that may be written.
func batchEditOutcomes(ctx context.Context, q queryRower, items []BatchEditItem, visible map[MediaID]Media) ([]BatchEditOutcome, []int, error) {
	outcomes := make([]BatchEditOutcome, len(items))
	encrypted := map[LibraryID]bool{}
	checked := map[LibraryID]bool{}
	seen := map[MediaID]bool{}
	writable := make([]int, 0, len(items))
	for i, item := range items {
		out := BatchEditOutcome{MediaID: item.MediaID, New: item.newValues()}
		media, ok := visible[item.MediaID]
		switch {
		case !ok:
			out.Problem = BatchEditProblemUnknownMedia
		case seen[item.MediaID] || !item.valid():
			out.Problem = BatchEditProblemInvalidValue
		}
		if ok {
			out.LibraryID, out.Title = media.LibraryID, media.Title
		}
		if out.Problem == "" {
			if !checked[media.LibraryID] {
				err := rejectEncryptedBulkEditLibrary(ctx, q, media.LibraryID)
				if err != nil && err.Error() != encryptedBulkEditError {
					return nil, nil, err
				}
				encrypted[media.LibraryID], checked[media.LibraryID] = err != nil, true
			}
			if encrypted[media.LibraryID] {
				out.Problem = BatchEditProblemEncrypted
			}
		}
		if out.Problem == "" {
			seen[item.MediaID] = true
			writable = append(writable, i)
		}
		outcomes[i] = out
	}
	return outcomes, writable, nil
}

// fillBatchEditOld reads the current values of each writable item's edited
// fields into its outcome.
func fillBatchEditOld(ctx context.Context, tx *sql.Tx, items []BatchEditItem, outcomes []BatchEditOutcome, writable []int, visible map[MediaID]Media) (map[MediaID][]MediaField, error) {
	ids := make([]MediaID, 0, len(writable))
	nameSet := map[string]bool{}
	names := []string{}
	for _, i := range writable {
		ids = append(ids, items[i].MediaID)
		for _, name := range items[i].fieldNames() {
			if !nameSet[name] {
				nameSet[name] = true
				names = append(names, name)
			}
		}
	}
	current, err := mediaFieldsBatchByNamesTx(ctx, tx, ids, names)
	if err != nil {
		return nil, err
	}
	prior := make(map[MediaID][]MediaField, len(writable))
	for _, i := range writable {
		item := items[i]
		edited := fieldNameSet(item.Fields)
		fields := make([]MediaField, 0, len(item.Fields))
		for _, f := range current[item.MediaID] {
			if edited[f.Name] {
				fields = append(fields, f)
			}
		}
		prior[item.MediaID] = fields
		old := make([]MediaField, 0, len(fields)+1)
		if item.Title != nil {
			old = append(old, MediaField{Name: batchEditTitleField, Type: EntityFieldText, Text: visible[item.MediaID].Title})
		}
		outcomes[i].Old = append(old, fields...)
	}
	return prior, nil
}

func batchEditIDs(items []BatchEditItem) []MediaID {
	ids := make([]MediaID, len(items))
	for i, item := range items {
		ids[i] = item.MediaID
	}
	return ids
}

// BatchEditPreview returns every item's diff without writing. A Media the
// caller cannot see reports unknown-media, never an existence oracle.
func (s *Store) BatchEditPreview(ctx context.Context, items []BatchEditItem, filter LibraryFilter) ([]BatchEditOutcome, error) {
	if len(items) > MaxBatchEditItems {
		return nil, ValidationError("batch edit is limited to 500 items")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	visible, err := s.visibleMediaBatchSQL(ctx, batchEditIDs(items), filter)
	if err != nil {
		return nil, err
	}
	outcomes, writable, err := batchEditOutcomes(ctx, s.catalogR, items, visible)
	if err != nil {
		return nil, err
	}
	tx, err := s.catalogR.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := fillBatchEditOld(ctx, tx, items, outcomes, writable, visible); err != nil {
		return nil, err
	}
	return outcomes, nil
}

// BatchEditApply writes every admissible item at the manual tier as one
// undoable bulk-edit batch and reports each item's outcome. Refused items are
// left untouched. When nothing is admissible no batch is written and the
// returned batch has an empty ID.
func (s *Store) BatchEditApply(ctx context.Context, items []BatchEditItem, filter LibraryFilter, now time.Time) (BulkOpBatch, []BatchEditOutcome, error) {
	empty := BulkOpBatch{Kind: opKindBulkEdit}
	if len(items) > MaxBatchEditItems {
		return empty, nil, ValidationError("batch edit is limited to 500 items")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return empty, nil, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return empty, nil, err
	}
	defer tx.Rollback()
	live, err := s.liveLibraryWriteFilter(ctx, tx, filter)
	if err != nil {
		return empty, nil, err
	}
	readers := mediaReaders{catalog: tx, encrypted: s.encryptedMediaReaderLocked}
	visible, err := visibleLibraryWriteMedia(ctx, readers, batchEditIDs(items), filter, live)
	if err != nil {
		return empty, nil, err
	}
	outcomes, writable, err := batchEditOutcomes(ctx, tx, items, visible)
	if err != nil {
		return empty, nil, err
	}
	if len(writable) == 0 {
		return empty, outcomes, nil
	}
	prior, err := fillBatchEditOld(ctx, tx, items, outcomes, writable, visible)
	if err != nil {
		return empty, nil, err
	}
	batchID, err := newBatchID()
	if err != nil {
		return empty, nil, err
	}
	if err := insertBatchTx(ctx, tx, batchID, opKindBulkEdit, now); err != nil {
		return empty, nil, err
	}
	journal := make([]batchItemInsert, len(writable))
	edited := make([]MediaID, len(writable))
	for seq, i := range writable {
		item := items[i]
		state := bulkEditItemState{Edited: item.fieldNames(), Fields: prior[item.MediaID]}
		if item.Title != nil {
			title := visible[item.MediaID].Title
			state.Title = &title
		}
		raw, err := json.Marshal(state)
		if err != nil {
			return empty, nil, err
		}
		journal[seq] = batchItemInsert{Seq: seq, MediaID: item.MediaID, PriorState: raw}
		edited[seq] = item.MediaID
	}
	if err := appendBatchItemsTx(ctx, tx, batchID, journal); err != nil {
		return empty, nil, err
	}
	for _, i := range writable {
		if err := writeBatchEditItemTx(ctx, tx, items[i]); err != nil {
			return empty, nil, err
		}
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return empty, nil, err
	}
	if eventErr := s.appendMediaEventsLocked(ctx, MediaEventUpdated, edited, nil, now); eventErr != nil {
		slog.Warn("media outbox events append failed", "kind", MediaEventUpdated, "count", len(edited), "error", eventErr)
	}
	return BulkOpBatch{ID: batchID, Kind: opKindBulkEdit, Affected: len(writable)}, outcomes, nil
}

// writeBatchEditItemTx writes one item's values at the manual tier.
func writeBatchEditItemTx(ctx context.Context, tx *sql.Tx, item BatchEditItem) error {
	if item.Title != nil {
		title := strings.TrimSpace(*item.Title)
		if err := updateMediaMetadataTx(ctx, tx, item.MediaID, MediaMetadata{Title: &title, Source: MutationSourceManual}); err != nil {
			return err
		}
	}
	return upsertMediaFieldsBatchTx(ctx, tx, []MediaID{item.MediaID}, item.Fields)
}
