package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/serverrole"
)

// Operator Part edits (CORE-3137, ADR-0068 amendment H). Each one journals an
// op_batch, so UndoBatch reverses it, and pins every file it touches
// (media_file.part_pinned), so a rescan refreshes the files' facts but keeps
// their Media, Version and Part position. They are generic: nothing here
// knows what kind of Media holds the Parts.
const (
	opKindCombineMedia = "combine-media"
	opKindSplitMedia   = "split-media"
	opKindReorderParts = "reorder-parts"
)

const (
	errPartEditMediaText     = "media not found"
	errPartEditVersionsText  = "only Media with a single Version can have their Parts edited"
	errPartEditPartsText     = "the Parts must belong to the Media"
	errPartEditMovedText     = "a Part in this edit has since moved or gone missing; edit it back first"
	errPartEditSlotTakenText = "another file now holds one of this edit's Part positions"
	errPartEditMotionText    = "a Media with a motion Part cannot have its Parts edited"
)

// partSlot is where one file sat: its Media, Version, Part position and pin.
type partSlot struct {
	Fingerprint string  `json:"fingerprint"`
	MediaID     MediaID `json:"mediaId"`
	Version     string  `json:"version"`
	Ordinal     int     `json:"ordinal"`
	Pinned      bool    `json:"pinned,omitempty"`
}

// partEditMedia is a Media row's state before a Part edit.
type partEditMedia struct {
	ID              MediaID `json:"id"`
	Existed         bool    `json:"existed"`
	Trashed         bool    `json:"trashed,omitempty"`
	DurationSeconds int     `json:"durationSeconds"`
	MultipartMS     int64   `json:"multipartDurationMs"`
	library         LibraryID
	path            string
}

// partEditState is the journal of one op_batch_item of a Part edit. The
// item's media_id is the Media the edit retired (combine), brought out
// (split) or reordered. Files and TargetFiles hold the prior slot of every
// file the edit moved or renumbered; Prior and TargetPrior the rows before.
type partEditState struct {
	Target        MediaID       `json:"target"`
	Files         []partSlot    `json:"files"`
	TargetFiles   []partSlot    `json:"targetFiles,omitempty"`
	Prior         partEditMedia `json:"prior"`
	TargetPrior   partEditMedia `json:"targetPrior"`
	OffsetSeconds int           `json:"offsetSeconds,omitempty"`
	Collections   []string      `json:"collections,omitempty"`
	Tags          []string      `json:"tags,omitempty"`
	Queue         []queueMove   `json:"queue,omitempty"`
}

// partEditMarkerMethods are the detected Marker methods a Part's position
// decides; an edit drops them and playback derives Part timings on demand.
var partEditMarkerMethods = []string{PartBoundaryMarkerMethod, ChapterImportMarkerMethod}

// CombineMedia folds sources into target as one multi-Part Media. The
// timeline is target's Parts, then each source's Parts in the order given,
// each keeping its own Part order. Each source leaves for Trash as a
// tombstone that keeps its own engagement, so a split or undo restores its
// id and resume state; its favourites, ratings, watchlist entries,
// Collection and tag memberships are copied onto target, its queue entries
// move there, and each Profile's resume point maps onto the new Part
// offsets when every duration before it is known. Encrypted Libraries are
// refused; their Media are not combined (MergeSplitVersions skips them too).
func (s *Store) CombineMedia(ctx context.Context, target MediaID, sources []MediaID, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	if target == "" || len(sources) == 0 {
		return BulkOpBatch{}, ValidationError("a target Media and at least one source Media are required")
	}
	if err := s.guardPartEdit(); err != nil {
		return BulkOpBatch{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardPartEditLocked(); err != nil {
		return BulkOpBatch{}, err
	}
	now = now.UTC()
	batchID, err := newBatchID()
	if err != nil {
		return BulkOpBatch{}, err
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
	tm, err := partEditMediaTx(ctx, tx, target, filter, live)
	if err != nil {
		return BulkOpBatch{}, err
	}
	targetParts, err := livePartsTx(ctx, tx, target)
	if err != nil {
		return BulkOpBatch{}, err
	}
	slots := pinnedSlots(target, targetParts, 0)
	offset, known := tm.DurationSeconds, tm.DurationSeconds > 0
	seen := map[MediaID]bool{target: true}
	states := make([]partEditState, 0, len(sources))
	for _, source := range sources {
		if source == "" || seen[source] {
			return BulkOpBatch{}, ValidationError("each source Media must be named once and differ from the target")
		}
		seen[source] = true
		sm, err := partEditMediaTx(ctx, tx, source, filter, live)
		if err != nil {
			return BulkOpBatch{}, err
		}
		if sm.library != tm.library {
			return BulkOpBatch{}, ValidationError("combined Media must be in the same Library")
		}
		var related bool
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM media_relation WHERE from_media_id = ? OR to_media_id = ?)
		`, source, source).Scan(&related); err != nil {
			return BulkOpBatch{}, err
		}
		if related {
			return BulkOpBatch{}, ValidationError("a Media in a relation cannot be combined into another")
		}
		parts, err := livePartsTx(ctx, tx, source)
		if err != nil {
			return BulkOpBatch{}, err
		}
		state := partEditState{Target: target, Files: parts, Prior: sm}
		if len(states) == 0 {
			state.TargetFiles, state.TargetPrior = targetParts, tm
		}
		if known {
			state.OffsetSeconds = offset
		}
		slots = append(slots, pinnedSlots(target, parts, len(slots))...)
		if state.Collections, state.Tags, err = copyPartEditMembershipTx(ctx, tx, source, target); err != nil {
			return BulkOpBatch{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE media SET trashed_at_ms = ? WHERE id = ? AND trashed_at_ms IS NULL`,
			timeToMillis(now), source); err != nil {
			return BulkOpBatch{}, err
		}
		if known && sm.DurationSeconds > 0 {
			offset += sm.DurationSeconds
		} else {
			known = false
		}
		states = append(states, state)
	}
	if err := insertBatchTx(ctx, tx, batchID, opKindCombineMedia, now); err != nil {
		return BulkOpBatch{}, err
	}
	if err := placePartsTx(ctx, tx, slots); err != nil {
		return BulkOpBatch{}, err
	}
	total := 0
	if known {
		total = offset
	}
	if err := setPartEditTimelineTx(ctx, tx, target, total, 0); err != nil {
		return BulkOpBatch{}, err
	}

	etx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return BulkOpBatch{}, err
	}
	defer etx.Rollback()
	for i := range states {
		state := &states[i]
		// A resume point maps when every runtime before its source is known
		// (OffsetSeconds is set only then); the source's own runtime may not be.
		if err := foldCombinedEngagementTx(ctx, etx, state.Prior.ID, target, state.OffsetSeconds, state.Prior.DurationSeconds, total, state.OffsetSeconds > 0); err != nil {
			return BulkOpBatch{}, err
		}
		if state.Queue, err = moveQueueEntriesTx(ctx, etx, state.Prior.ID, target); err != nil {
			return BulkOpBatch{}, err
		}
		prior, err := json.Marshal(state)
		if err != nil {
			return BulkOpBatch{}, err
		}
		if err := appendBatchItemTx(ctx, tx, batchID, i, state.Prior.ID, prior); err != nil {
			return BulkOpBatch{}, err
		}
	}
	if err := s.commitPartEdit(ctx, tx, etx, live, batchID, func() error {
		return s.revertPartEditQueueLocked(ctx, target, states, false)
	}); err != nil {
		return BulkOpBatch{}, err
	}
	deleted := mediaDeletedPayload(tm.library)
	for _, state := range states {
		s.emitPartEditEvent(ctx, MediaEventDeleted, state.Prior.ID, deleted, now)
	}
	s.emitPartEditEvent(ctx, MediaEventUpdated, target, nil, now)
	return BulkOpBatch{ID: batchID, Kind: opKindCombineMedia, Affected: len(states)}, nil
}

// SplitMedia moves the named Parts out of mediaID into a Media of their own,
// keeping their timeline order. When the Parts are exactly the ones a combine
// took from a source still in Trash, that source comes back with its id,
// engagement and resume state; otherwise the Parts get a new Media whose id
// derives from the first Part's content, the way a scan names one. At least
// one Part stays behind. Both Media are pinned.
func (s *Store) SplitMedia(ctx context.Context, mediaID MediaID, partIDs []string, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	if mediaID == "" || len(partIDs) == 0 {
		return BulkOpBatch{}, ValidationError("a Media and at least one Part are required")
	}
	if err := s.guardPartEdit(); err != nil {
		return BulkOpBatch{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardPartEditLocked(); err != nil {
		return BulkOpBatch{}, err
	}
	now = now.UTC()
	batchID, err := newBatchID()
	if err != nil {
		return BulkOpBatch{}, err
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
	m, err := partEditMediaTx(ctx, tx, mediaID, filter, live)
	if err != nil {
		return BulkOpBatch{}, err
	}
	parts, err := livePartsTx(ctx, tx, mediaID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	wanted, err := partIDSet(partIDs, parts)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if len(wanted) >= len(parts) {
		return BulkOpBatch{}, ValidationError("at least one Part must stay on the Media")
	}
	var moved, kept []partSlot
	for _, part := range parts {
		if wanted[part.Fingerprint] {
			moved = append(moved, part)
		} else {
			kept = append(kept, part)
		}
	}
	origin, err := combinedSourceTx(ctx, tx, mediaID, wanted)
	if err != nil {
		return BulkOpBatch{}, err
	}
	splitID := origin.Prior.ID
	if splitID == "" {
		splitID = mediaIDForFingerprint(moved[0].Fingerprint)
	}
	prior, err := splitTargetPriorTx(ctx, tx, splitID, m.library)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if prior.Existed {
		if _, err := restoreMediaTx(ctx, tx, splitID, now); err != nil {
			return BulkOpBatch{}, err
		}
	} else if _, err := tx.ExecContext(ctx, `
		INSERT INTO media(id, library_id, title, duration_seconds, container, codec, video_width, video_height, media_class, mutated_by, extra)
		SELECT ?, library_id, ?, 0, container, codec, video_width, video_height, media_class, 'manager', 0
		FROM media WHERE id = ?
	`, splitID, partTitle(moved[0].Fingerprint, ctx, tx), mediaID); err != nil {
		return BulkOpBatch{}, err
	}
	if err := insertBatchTx(ctx, tx, batchID, opKindSplitMedia, now); err != nil {
		return BulkOpBatch{}, err
	}
	slots := append(pinnedSlots(mediaID, kept, 0), pinnedSlots(splitID, moved, 0)...)
	if err := placePartsTx(ctx, tx, slots); err != nil {
		return BulkOpBatch{}, err
	}
	// Per-Part runtimes are not stored, so the two totals stay exact only
	// when this split returns a combined source; otherwise they are unknown
	// until playback or a scan measures them.
	splitDuration, keptDuration := 0, 0
	if origin.Prior.ID != "" && origin.Prior.DurationSeconds > 0 && m.DurationSeconds > origin.Prior.DurationSeconds {
		splitDuration, keptDuration = origin.Prior.DurationSeconds, m.DurationSeconds-origin.Prior.DurationSeconds
	}
	if err := setPartEditTimelineTx(ctx, tx, splitID, splitDuration, origin.Prior.MultipartMS); err != nil {
		return BulkOpBatch{}, err
	}
	if err := setPartEditTimelineTx(ctx, tx, mediaID, keptDuration, 0); err != nil {
		return BulkOpBatch{}, err
	}
	var etx *sql.Tx
	if origin.Prior.ID != "" && origin.OffsetSeconds > 0 && origin.Prior.DurationSeconds > 0 {
		if etx, err = s.eventsW.BeginTx(ctx, nil); err != nil {
			return BulkOpBatch{}, err
		}
		defer etx.Rollback()
		if err := mapCombinedResumeToSplitTx(ctx, etx, mediaID, splitID, origin.OffsetSeconds, origin.Prior.DurationSeconds); err != nil {
			return BulkOpBatch{}, err
		}
	}
	state := partEditState{Target: mediaID, Files: parts, Prior: prior, TargetPrior: m}
	journal, err := json.Marshal(state)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if err := appendBatchItemTx(ctx, tx, batchID, 0, splitID, journal); err != nil {
		return BulkOpBatch{}, err
	}
	if err := s.commitPartEdit(ctx, tx, etx, live, batchID, nil); err != nil {
		return BulkOpBatch{}, err
	}
	s.emitPartEditEvent(ctx, MediaEventCreated, splitID, nil, now)
	s.emitPartEditEvent(ctx, MediaEventUpdated, mediaID, nil, now)
	return BulkOpBatch{ID: batchID, Kind: opKindSplitMedia, Affected: 1}, nil
}

// ReorderParts sets the playback order of a Media's Parts to partIDs, which
// must name every Part once, and pins it. The Part boundary Markers the old
// order decided are dropped; the total runtime is unchanged.
func (s *Store) ReorderParts(ctx context.Context, mediaID MediaID, partIDs []string, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	if mediaID == "" || len(partIDs) == 0 {
		return BulkOpBatch{}, ValidationError("a Media and its Parts are required")
	}
	if err := s.guardPartEdit(); err != nil {
		return BulkOpBatch{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardPartEditLocked(); err != nil {
		return BulkOpBatch{}, err
	}
	now = now.UTC()
	batchID, err := newBatchID()
	if err != nil {
		return BulkOpBatch{}, err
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
	m, err := partEditMediaTx(ctx, tx, mediaID, filter, live)
	if err != nil {
		return BulkOpBatch{}, err
	}
	parts, err := livePartsTx(ctx, tx, mediaID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	if _, err := partIDSet(partIDs, parts); err != nil {
		return BulkOpBatch{}, err
	}
	if len(partIDs) != len(parts) {
		return BulkOpBatch{}, ValidationError("a reorder must name every Part of the Media once")
	}
	byID := make(map[string]partSlot, len(parts))
	for _, part := range parts {
		byID[part.Fingerprint] = part
	}
	ordered := make([]partSlot, 0, len(parts))
	for _, id := range partIDs {
		ordered = append(ordered, byID[id])
	}
	if err := insertBatchTx(ctx, tx, batchID, opKindReorderParts, now); err != nil {
		return BulkOpBatch{}, err
	}
	if err := placePartsTx(ctx, tx, pinnedSlots(mediaID, ordered, 0)); err != nil {
		return BulkOpBatch{}, err
	}
	if err := setPartEditTimelineTx(ctx, tx, mediaID, m.DurationSeconds, m.MultipartMS); err != nil {
		return BulkOpBatch{}, err
	}
	journal, err := json.Marshal(partEditState{Target: mediaID, Files: parts, Prior: m, TargetPrior: m})
	if err != nil {
		return BulkOpBatch{}, err
	}
	if err := appendBatchItemTx(ctx, tx, batchID, 0, mediaID, journal); err != nil {
		return BulkOpBatch{}, err
	}
	if err := s.commitPartEdit(ctx, tx, nil, live, batchID, nil); err != nil {
		return BulkOpBatch{}, err
	}
	s.emitPartEditEvent(ctx, MediaEventUpdated, mediaID, nil, now)
	return BulkOpBatch{ID: batchID, Kind: opKindReorderParts, Affected: 1}, nil
}

// undoPartEditBatch reverses a combine, split or reorder: every journaled
// file returns to its prior Media, Version, Part position and pin; each Media
// gets its prior runtime and Trash state back; a combine's copied
// memberships leave the target and its queue moves point back. Copied
// favourites, ratings, watchlist entries and resume points stay on the
// target, as a merge undo leaves them; each source kept its own. A file that
// has since left the edit's Media, gone missing or lost its slot refuses the
// undo, which leaves the journal pending.
func (s *Store) undoPartEditBatch(ctx context.Context, batchID, kind string, filter LibraryFilter, now time.Time) (BulkOpBatch, error) {
	if err := s.guardPartEdit(); err != nil {
		return BulkOpBatch{}, err
	}
	items, err := batchItems(ctx, s.catalogR, batchID)
	if err != nil {
		return BulkOpBatch{}, err
	}
	now = now.UTC()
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
	states := make([]partEditState, len(items))
	involved := map[MediaID]bool{}
	var slots []partSlot
	for i, item := range items {
		if err := json.Unmarshal([]byte(item.PriorState), &states[i]); err != nil {
			return BulkOpBatch{}, err
		}
		state := states[i]
		for _, id := range []MediaID{item.MediaID, state.Target} {
			if involved[id] {
				continue
			}
			ok, err := undoMediaTargetTx(ctx, tx, id, filter, live)
			if err != nil {
				return BulkOpBatch{}, err
			}
			if !ok {
				return BulkOpBatch{}, ValidationError("a Media in this edit has been purged, so it cannot be undone")
			}
			involved[id] = true
		}
		slots = append(append(slots, state.Files...), state.TargetFiles...)
	}
	for _, slot := range slots {
		var owner MediaID
		err := tx.QueryRowContext(ctx, `
			SELECT media_id FROM media_file WHERE content_fingerprint = ? AND missing_at_ms IS NULL
		`, slot.Fingerprint).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !involved[owner] {
			return BulkOpBatch{}, ValidationError(errPartEditMovedText)
		}
		if err != nil {
			return BulkOpBatch{}, err
		}
	}
	if err := placePartsTx(ctx, tx, slots); err != nil {
		return BulkOpBatch{}, err
	}
	changed := map[MediaID]string{}
	for i := len(states) - 1; i >= 0; i-- {
		state := states[i]
		for _, prior := range []partEditMedia{state.Prior, state.TargetPrior} {
			if prior.ID == "" {
				continue
			}
			event, err := restorePartEditMediaTx(ctx, tx, prior, now)
			if err != nil {
				return BulkOpBatch{}, err
			}
			changed[prior.ID] = event
		}
		if err := dropPartEditMembershipTx(ctx, tx, state); err != nil {
			return BulkOpBatch{}, err
		}
	}
	var etx *sql.Tx
	if kind == opKindCombineMedia {
		if etx, err = s.eventsW.BeginTx(ctx, nil); err != nil {
			return BulkOpBatch{}, err
		}
		defer etx.Rollback()
		for _, state := range states {
			for _, m := range state.Queue {
				if err := repointQueueEntryTx(ctx, etx, m, state.Target, state.Prior.ID); err != nil {
					return BulkOpBatch{}, err
				}
			}
		}
	}
	if err := s.commitPartEdit(ctx, tx, etx, live, "", func() error {
		return s.revertPartEditQueueLocked(ctx, states[0].Target, states, true)
	}); err != nil {
		return BulkOpBatch{}, err
	}
	for id, event := range changed {
		var payload []byte
		if event == MediaEventDeleted {
			var lib LibraryID
			if err := s.catalogR.QueryRowContext(ctx, `SELECT library_id FROM media WHERE id = ?`, id).Scan(&lib); err == nil {
				payload = mediaDeletedPayload(lib)
			}
		}
		s.emitPartEditEvent(ctx, event, id, payload, now)
	}
	return BulkOpBatch{ID: batchID, Kind: kind, Affected: len(states)}, nil
}

func (s *Store) guardPartEdit() error {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return err
	}
	return s.guardAuthority(serverrole.FaceEngagement)
}

func (s *Store) guardPartEditLocked() error {
	if err := s.guardLocked(); err != nil {
		return err
	}
	if s.trashDisabled {
		return ValidationError("trash is off, and a Part edit must be undoable; turn Trash on first")
	}
	return nil
}

// commitPartEdit commits the events transaction (when there is one) and then
// the catalog one, refusing an expired session first. A catalog commit that
// fails after the events commit runs revert to put the queue back.
func (s *Store) commitPartEdit(ctx context.Context, tx, etx *sql.Tx, live LibraryFilter, batchID string, revert func() error) error {
	if live.writeScope.session != "" {
		if err := live.writeScope.checkDeadline(s.serverNow()); err != nil {
			return err
		}
	}
	if etx != nil {
		if err := etx.Commit(); err != nil {
			return err
		}
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		if etx == nil || revert == nil {
			return err
		}
		return errors.Join(fmt.Errorf("part edit %s: catalog commit failed: %w", batchID, err), revert())
	}
	return nil
}

func (s *Store) emitPartEditEvent(ctx context.Context, kind string, id MediaID, payload []byte, now time.Time) {
	if err := s.appendMediaEventLocked(ctx, kind, id, payload, now); err != nil {
		slog.Warn("media outbox event append failed", "kind", kind, "media", id, "error", err)
	}
}

// revertPartEditQueueLocked puts back the queue moves an events commit made
// when the catalog commit after it failed: undone reverses an undo's moves.
func (s *Store) revertPartEditQueueLocked(ctx context.Context, target MediaID, states []partEditState, undone bool) error {
	ctx = context.WithoutCancel(ctx)
	tx, err := s.eventsW.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, state := range states {
		from, to := target, state.Prior.ID
		if undone {
			from, to = to, from
		}
		for _, m := range state.Queue {
			if err := repointQueueEntryTx(ctx, tx, m, from, to); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// partEditMediaTx loads a live, visible, shared-catalog Media with a single
// Version for a Part edit.
func partEditMediaTx(ctx context.Context, tx *sql.Tx, id MediaID, request, live LibraryFilter) (partEditMedia, error) {
	if _, err := visibleMediaTx(ctx, tx, id, live); errors.Is(err, errMediaNotVisible) {
		return partEditMedia{}, ValidationError(errPartEditMediaText)
	} else if err != nil {
		return partEditMedia{}, err
	}
	if err := undoMediaCertifiedTx(ctx, tx, request, live, id); errors.Is(err, errUndoTargetHidden) {
		return partEditMedia{}, ValidationError(errPartEditMediaText)
	} else if err != nil {
		return partEditMedia{}, err
	}
	m := partEditMedia{ID: id, Existed: true}
	var trashed sql.NullInt64
	var encrypted int
	err := tx.QueryRowContext(ctx, `
		SELECT m.library_id, m.trashed_at_ms, m.duration_seconds, m.multipart_duration_ms, l.encrypted
		FROM media m JOIN library l ON l.id = m.library_id WHERE m.id = ?
	`, id).Scan(&m.library, &trashed, &m.DurationSeconds, &m.MultipartMS, &encrypted)
	if err != nil {
		return partEditMedia{}, err
	}
	if trashed.Valid {
		return partEditMedia{}, ValidationError(errPartEditMediaText)
	}
	if encrypted != 0 {
		return partEditMedia{}, ValidationError("a Media in an encrypted Library cannot have its Parts edited")
	}
	var versions int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM media_file WHERE media_id = ? AND missing_at_ms IS NULL AND version_label <> ''
	`, id).Scan(&versions); err != nil {
		return partEditMedia{}, err
	}
	if versions > 0 {
		return partEditMedia{}, ValidationError(errPartEditVersionsText)
	}
	return m, nil
}

// livePartsTx lists a Media's available Parts in timeline order.
func livePartsTx(ctx context.Context, tx *sql.Tx, id MediaID) ([]partSlot, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT content_fingerprint, version_label, part_ordinal, part_pinned, part_role FROM media_file
		WHERE media_id = ? AND missing_at_ms IS NULL
		ORDER BY version_label, part_ordinal, rowid
	`, id)
	if err != nil {
		return nil, err
	}
	var parts []partSlot
	motion := false
	for rows.Next() {
		part := partSlot{MediaID: id}
		var pinned int
		var role string
		if err := rows.Scan(&part.Fingerprint, &part.Version, &part.Ordinal, &pinned, &role); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		part.Pinned = pinned != 0
		motion = motion || role != ""
		parts = append(parts, part)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if motion {
		// A motion Part is no sequential Part (ADR-0045 amendment A.1), so
		// combine, split and reorder leave its Media alone.
		return nil, ValidationError(errPartEditMotionText)
	}
	if len(parts) == 0 {
		return nil, ValidationError("the Media has no available Parts")
	}
	return parts, nil
}

// pinnedSlots places parts on mediaID's default Version from ordinal first
// on, pinned.
func pinnedSlots(mediaID MediaID, parts []partSlot, first int) []partSlot {
	slots := make([]partSlot, len(parts))
	for i, part := range parts {
		slots[i] = partSlot{Fingerprint: part.Fingerprint, MediaID: mediaID, Ordinal: first + i, Pinned: true}
	}
	return slots
}

// partIDSet checks partIDs name distinct Parts of parts.
func partIDSet(partIDs []string, parts []partSlot) (map[string]bool, error) {
	set := make(map[string]bool, len(partIDs))
	for _, id := range partIDs {
		if set[id] || !slices.ContainsFunc(parts, func(p partSlot) bool { return p.Fingerprint == id }) {
			return nil, ValidationError(errPartEditPartsText)
		}
		set[id] = true
	}
	return set, nil
}

// placePartsTx moves each file to its slot. Every file first leaves for a
// unique negative position, so a permutation never collides with itself on
// the available-slot index; a slot another file holds refuses the edit.
func placePartsTx(ctx context.Context, tx *sql.Tx, slots []partSlot) error {
	for _, slot := range slots {
		if _, err := tx.ExecContext(ctx, `
			UPDATE media_file SET part_ordinal = -1 - rowid WHERE content_fingerprint = ?
		`, slot.Fingerprint); err != nil {
			return err
		}
	}
	for _, slot := range slots {
		if _, err := tx.ExecContext(ctx, `
			UPDATE media_file SET media_id = ?, version_label = ?, part_ordinal = ?, part_pinned = ?, part_role = ''
			WHERE content_fingerprint = ?
		`, slot.MediaID, slot.Version, slot.Ordinal, boolInt(slot.Pinned), slot.Fingerprint); err != nil {
			if isUniqueConstraint(err) {
				return ValidationError(errPartEditSlotTakenText)
			}
			return err
		}
	}
	return nil
}

// setPartEditTimelineTx records a Media's runtime after an edit (0 when not
// known) and drops the detected Markers its Part boundaries decided.
func setPartEditTimelineTx(ctx context.Context, tx *sql.Tx, id MediaID, durationSeconds int, multipartMS int64) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE media SET duration_seconds = ?, multipart_duration_ms = ? WHERE id = ?
	`, durationSeconds, multipartMS, id); err != nil {
		return err
	}
	for _, method := range partEditMarkerMethods {
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM marker WHERE media_id = ? AND provenance = ? AND method = ?
		`, id, string(ProvenanceDetected), method); err != nil {
			return err
		}
	}
	return nil
}

// copyPartEditMembershipTx copies the Collection and tag memberships from
// holds and to lacks onto to, returning the keys it added.
func copyPartEditMembershipTx(ctx context.Context, tx *sql.Tx, from, to MediaID) ([]string, []string, error) {
	collections, err := copyMediaMembershipTx(ctx, tx, `
		SELECT collection_id FROM collection_media AS c
		WHERE media_id = ? AND NOT EXISTS (
		  SELECT 1 FROM collection_media WHERE collection_id = c.collection_id AND media_id = ?)
		ORDER BY collection_id
	`, `
		INSERT INTO collection_media(collection_id, media_id, sort_order, added_at_ms)
		SELECT collection_id, ?, sort_order, added_at_ms FROM collection_media
		WHERE collection_id = ? AND media_id = ?
	`, from, to)
	if err != nil {
		return nil, nil, err
	}
	tags, err := copyMediaMembershipTx(ctx, tx, `
		SELECT tag_id FROM media_tag AS t
		WHERE media_id = ? AND NOT EXISTS (
		  SELECT 1 FROM media_tag WHERE tag_id = t.tag_id AND media_id = ?)
		ORDER BY tag_id
	`, `
		INSERT INTO media_tag(tag_id, media_id)
		SELECT tag_id, ? FROM media_tag WHERE tag_id = ? AND media_id = ?
	`, from, to)
	return collections, tags, err
}

func dropPartEditMembershipTx(ctx context.Context, tx *sql.Tx, state partEditState) error {
	for _, collection := range state.Collections {
		if _, err := tx.ExecContext(ctx, `DELETE FROM collection_media WHERE collection_id = ? AND media_id = ?`,
			collection, state.Target); err != nil {
			return err
		}
	}
	for _, tag := range state.Tags {
		if _, err := tx.ExecContext(ctx, `DELETE FROM media_tag WHERE tag_id = ? AND media_id = ?`,
			tag, state.Target); err != nil {
			return err
		}
	}
	return nil
}

// restorePartEditMediaTx puts a Media row back as the edit found it: a row
// the edit created, or one it brought back from Trash, returns to Trash.
func restorePartEditMediaTx(ctx context.Context, tx *sql.Tx, prior partEditMedia, now time.Time) (string, error) {
	if _, err := tx.ExecContext(ctx, `
		UPDATE media SET duration_seconds = ?, multipart_duration_ms = ? WHERE id = ?
	`, prior.DurationSeconds, prior.MultipartMS, prior.ID); err != nil {
		return "", err
	}
	if err := setPartEditTimelineTx(ctx, tx, prior.ID, prior.DurationSeconds, prior.MultipartMS); err != nil {
		return "", err
	}
	if !prior.Existed || prior.Trashed {
		_, err := tx.ExecContext(ctx, `UPDATE media SET trashed_at_ms = ? WHERE id = ? AND trashed_at_ms IS NULL`,
			timeToMillis(now), prior.ID)
		return MediaEventDeleted, err
	}
	restored, err := restoreMediaTx(ctx, tx, prior.ID, now)
	if err != nil {
		return "", err
	}
	if restored {
		return MediaEventCreated, nil
	}
	return MediaEventUpdated, nil
}

// combinedSourceTx finds the source a live combine into target took exactly
// the Parts in wanted from, while that source is still in Trash.
func combinedSourceTx(ctx context.Context, tx *sql.Tx, target MediaID, wanted map[string]bool) (partEditState, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT i.prior_state FROM op_batch_item i
		JOIN op_batch b ON b.id = i.batch_id
		JOIN media m ON m.id = i.media_id
		WHERE b.kind = ? AND b.undone_at_ms = 0 AND m.trashed_at_ms IS NOT NULL
		  AND json_extract(i.prior_state, '$.target') = ?
		ORDER BY b.created_at_ms DESC, i.seq DESC
	`, opKindCombineMedia, target)
	if err != nil {
		return partEditState{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return partEditState{}, err
		}
		var state partEditState
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			return partEditState{}, err
		}
		if len(state.Files) != len(wanted) {
			continue
		}
		if !slices.ContainsFunc(state.Files, func(f partSlot) bool { return !wanted[f.Fingerprint] }) {
			return state, nil
		}
	}
	return partEditState{}, rows.Err()
}

// splitTargetPriorTx reads the row a split will use for id: absent, or in
// Trash in library. A live row, or one in another Library, refuses the split.
func splitTargetPriorTx(ctx context.Context, tx *sql.Tx, id MediaID, library LibraryID) (partEditMedia, error) {
	prior := partEditMedia{ID: id}
	var owner LibraryID
	var trashed sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT library_id, trashed_at_ms, duration_seconds, multipart_duration_ms FROM media WHERE id = ?
	`, id).Scan(&owner, &trashed, &prior.DurationSeconds, &prior.MultipartMS)
	if errors.Is(err, sql.ErrNoRows) {
		return prior, nil
	}
	if err != nil {
		return partEditMedia{}, err
	}
	if owner != library || !trashed.Valid {
		return partEditMedia{}, ValidationError("another Media already holds these Parts' identity; split a different set")
	}
	prior.Existed, prior.Trashed = true, true
	return prior, nil
}

// partTitle names a new Media after its first Part's file.
func partTitle(fingerprint string, ctx context.Context, tx *sql.Tx) string {
	var path string
	if err := tx.QueryRowContext(ctx, `SELECT path FROM media_file WHERE content_fingerprint = ?`, fingerprint).Scan(&path); err != nil {
		return ""
	}
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// foldCombinedEngagementTx copies a combined source's favourites, ratings
// and watchlist entries onto target without overwriting target's own, and
// carries each Profile's resume point to target at offset when mapped. The
// newer of the two resume points wins; the combined Media counts as watched
// only when both were. Without a mapping there is no resume point to carry, so
// only a finished target is changed: it reads unwatched from the start again.
func foldCombinedEngagementTx(ctx context.Context, tx *sql.Tx, source, target MediaID, offset, sourceDuration, total int, mapped bool) error {
	for _, stmt := range []string{
		`INSERT OR IGNORE INTO media_favorite(profile_id, media_id, favorited_at_ms)
		 SELECT profile_id, ?, favorited_at_ms FROM media_favorite WHERE media_id = ?`,
		`INSERT OR IGNORE INTO item_rating(profile_id, target_kind, target_id, rating, rated_at_ms)
		 SELECT profile_id, target_kind, ?, rating, rated_at_ms FROM item_rating
		 WHERE target_kind = 'media' AND target_id = ?`,
		`INSERT OR IGNORE INTO watchlist_item(profile_id, target_kind, target_id, added_at_ms)
		 SELECT profile_id, target_kind, ?, added_at_ms FROM watchlist_item
		 WHERE target_kind = 'media' AND target_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, target, source); err != nil {
			return err
		}
	}
	events, err := versionMergeProgressEventsTx(ctx, tx, source, target, true)
	if err != nil {
		return err
	}
	unseen, err := watchedWithoutSourceTx(ctx, tx, source, target)
	if err != nil {
		return err
	}
	events = append(events, unseen...)
	for _, event := range events {
		event.Operation = playbackProjectionOperationCombineParts
		event.MergedFromMediaID = string(source)
		position := offset + event.PositionSeconds
		if event.Watched && sourceDuration > 0 {
			position = offset + sourceDuration
		}
		watched, playCount := false, event.ExplicitCount
		var current struct {
			position, playCount int
			watched, hidden     bool
			updated             int64
			lastPlayed          sql.NullInt64
		}
		err := tx.QueryRowContext(ctx, `
			SELECT position_seconds, play_count, watched, continue_hidden, updated_at_ms, last_played_at_ms
			FROM playback_progress WHERE profile_id = ? AND media_id = ?
		`, event.ProfileID, target).Scan(&current.position, &current.playCount, &current.watched,
			&current.hidden, &current.updated, &current.lastPlayed)
		switch {
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return err
		case !mapped && (err != nil || !current.watched || event.Watched):
			continue
		case err != nil:
		default:
			watched = current.watched && event.Watched
			if current.watched {
				// A finished target stands at its end, where source begins.
				current.position = offset
			}
			playCount = max(current.playCount, playCount)
			if current.updated >= event.UpdatedAtMS {
				position, event.UpdatedAtMS, event.ContinueHidden = current.position, current.updated, current.hidden
			}
			if current.lastPlayed.Valid && (event.LastPlayedAtMS == nil || current.lastPlayed.Int64 > *event.LastPlayedAtMS) {
				event.LastPlayedAtMS = &current.lastPlayed.Int64
			}
		}
		if !mapped {
			position = 0
		}
		event.PositionSeconds, event.Watched, event.PlayCount, event.ExplicitCount = position, watched, playCount, playCount
		// The source's own runtime would sit behind the mapped position; the
		// combined runtime is unknown (0) until every Part's runtime is.
		event.DurationSeconds = total
		if err := recordVersionMergeProgressTx(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}

// watchedWithoutSourceTx returns, for each Profile that finished target and
// never played source, an event standing at the start of source: the combined
// Media then resumes where the finished Parts end instead of reading watched.
func watchedWithoutSourceTx(ctx context.Context, tx *sql.Tx, source, target MediaID) ([]playbackProjectionEvent, error) {
	events, err := versionMergeProgressEventsTx(ctx, tx, target, source, false)
	if err != nil {
		return nil, err
	}
	events = slices.DeleteFunc(events, func(event playbackProjectionEvent) bool { return !event.Watched })
	for i := range events {
		events[i].MediaID = string(target)
		events[i].PositionSeconds, events[i].Watched = 0, false
	}
	return events, nil
}

// mapCombinedResumeToSplitTx carries progress a Profile made on the combined
// Media inside the returned source's Parts back to that source: a resume point
// in [offset, offset+sourceDuration] that is newer than the source's own row
// becomes position-offset there. A position outside that range, or a source row
// that is as new, is left as it was. Watched state and play count stay the
// source's own.
func mapCombinedResumeToSplitTx(ctx context.Context, tx *sql.Tx, combined, split MediaID, offset, sourceDuration int) error {
	if offset <= 0 || sourceDuration <= 0 {
		return nil
	}
	events, err := versionMergeProgressEventsTx(ctx, tx, combined, split, true)
	if err != nil {
		return err
	}
	for _, event := range events {
		if event.PositionSeconds < offset || event.PositionSeconds > offset+sourceDuration {
			continue
		}
		var own struct {
			playCount  int
			watched    bool
			updated    int64
			lastPlayed sql.NullInt64
		}
		err := tx.QueryRowContext(ctx, `
			SELECT play_count, watched, updated_at_ms, last_played_at_ms
			FROM playback_progress WHERE profile_id = ? AND media_id = ?
		`, event.ProfileID, split).Scan(&own.playCount, &own.watched, &own.updated, &own.lastPlayed)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			event.PlayCount, event.Watched = 0, false
		case err != nil:
			return err
		default:
			if own.updated >= event.UpdatedAtMS {
				continue
			}
			event.PlayCount, event.Watched = own.playCount, own.watched
			event.LastPlayedAtMS = nullInt64Ptr(own.lastPlayed)
		}
		event.Operation = playbackProjectionOperationCombineParts
		event.MergedFromMediaID = string(combined)
		event.PositionSeconds -= offset
		event.DurationSeconds = sourceDuration
		event.ExplicitCount = event.PlayCount
		if err := recordVersionMergeProgressTx(ctx, tx, event); err != nil {
			return err
		}
	}
	return nil
}
