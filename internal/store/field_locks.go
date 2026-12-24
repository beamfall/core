package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Per-field source-precedence locks. A field is locked when its recorded
// write source is manual or local (media_field_provenance.source): nothing
// below it in the precedence order (an identification, a per-item refresh, a
// re-match, a scan) may overwrite it. Local values come from sidecar files the
// operator keeps beside the media and unlock when the sidecar goes away. An admin edit locks the
// fields it writes; the Console reads and toggles the lock explicitly here.
// Fields with a legacy media.<field>_identified column keep it in step, so a
// scan import also leaves a locked value alone. The fields are named by the
// generic metadata shape (title / sortTitle / summary / year / artwork
// slots), never by domain (invariant #1); a plugin-declared field that holds a
// value on the item is lockable by its declared name.

// lockableFields is the fixed set of Media metadata fields that carry a
// source-precedence lock. The order is stable so the wire list is
// deterministic. Mirror is the constant statement that keeps the legacy
// media.<field>_identified boolean in step, or "" when the field has none.
var lockableFields = []struct {
	Field  string
	Mirror string
}{
	{Field: "title", Mirror: "UPDATE media SET title_identified = ? WHERE id = ?"},
	{Field: "sortTitle"},
	{Field: "summary", Mirror: "UPDATE media SET summary_identified = ? WHERE id = ?"},
	{Field: "year", Mirror: "UPDATE media SET year_identified = ? WHERE id = ?"},
	{Field: ArtworkLockField("poster")},
	{Field: ArtworkLockField("backdrop")},
	{Field: ArtworkLockField("thumb")},
	{Field: ArtworkLockField("logo")},
	{Field: ArtworkLockField("banner")},
	{Field: ArtworkLockField("clearart")},
	{Field: ArtworkLockField("disc")},
	{Field: ArtworkLockField("season-poster")},
	{Field: ArtworkLockField("portrait")},
	{Field: ArtworkLockField("square")},
}

// ArtworkLockField names the lock field for one artwork slot: a locked slot is
// not refetched by an identification or a per-item refresh. Hyphenated slots
// camel-case ("season-poster" locks as "artworkSeasonPoster"). The slot list
// above mirrors artwork.KnownSlots, which the store cannot import; a graph
// test keeps the two in step.
func ArtworkLockField(slot string) string {
	var b strings.Builder
	b.WriteString("artwork")
	for _, part := range strings.Split(slot, "-") {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	return b.String()
}

func lockMirror(field string) (string, bool) {
	for _, f := range lockableFields {
		if f.Field == field {
			return f.Mirror, true
		}
	}
	return "", false
}

// MediaFieldLock is one field's source-precedence lock state on the wire.
type MediaFieldLock struct {
	Field  string
	Locked bool
	// Local reports a lock held by a local sidecar rather than an operator: it
	// lifts only when the sidecar stops stating the field, so it is not one an
	// operator clears.
	Local bool
}

// MediaFieldLocks returns the per-field source-precedence lock state for one
// visible Media: the fixed lockable fields in their stable order, then every
// other locked field (plugin-declared fields an admin edited) by name. A
// hidden or unknown Media answers "media not found" — the filter gates
// visibility exactly like Media() so this is never an existence oracle.
func (s *Store) MediaFieldLocks(ctx context.Context, id MediaID, filter LibraryFilter) ([]MediaFieldLock, error) {
	if id == "" {
		return nil, ValidationError("media ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	// Visibility first: reuse the reveal/Library-filtered read so a restricted
	// Media never reveals its lock state to an unrevealed caller.
	// The lock records live on the catalog plane that owns the Media's
	// Library — an encrypted Library's Media are not in the default plane.
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.visibleMediaSQLFrom(ctx, plane.reader, id, filter); err != nil {
		return nil, err
	}
	return mediaFieldLocksFrom(ctx, plane.reader, id)
}

// SetMediaFieldLock sets or clears one field's source-precedence lock on a
// visible Media, returning the full refreshed lock set. Setting a lock raises
// the field's recorded source to manual, pinning the current value against
// identifications, refreshes, re-matches and scans; clearing it drops the
// record so the next of those fills the field again. An unknown field or a
// hidden/unknown Media is rejected before any write.
func (s *Store) SetMediaFieldLock(ctx context.Context, id MediaID, field string, locked bool, filter LibraryFilter) ([]MediaFieldLock, error) {
	return s.setMediaFieldLock(ctx, id, field, locked, filter, "", nil)
}

// RevertArtworkFieldLock clears the lock and applied selection together.
// journal, when set, runs only after the write is authorized and only for a
// plaintext Library. It returns the revert's identity, which the same
// transaction records, so recovery replays a journal only for a revert the
// catalog committed. It must not call back into the Store.
func (s *Store) RevertArtworkFieldLock(ctx context.Context, id MediaID, slot string, filter LibraryFilter, journal func() (string, error)) ([]MediaFieldLock, error) {
	return s.setMediaFieldLock(ctx, id, ArtworkLockField(slot), false, filter, slot, journal)
}

func (s *Store) setMediaFieldLock(ctx context.Context, id MediaID, field string, locked bool, filter LibraryFilter, revertSlot string, journal func() (string, error)) ([]MediaFieldLock, error) {
	if id == "" {
		return nil, ValidationError("media ID is required")
	}
	if field == "" {
		return nil, ValidationError("unknown lockable field")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, id)
	if err != nil {
		return nil, err
	}
	catalog, tx, release, err := s.beginCatalogPlaneWrite(ctx, plane)
	if err != nil {
		return nil, err
	}
	defer release()
	live, err := s.liveLibraryWriteFilter(ctx, catalog, filter)
	if err != nil {
		return nil, err
	}
	visible, err := visibleLibraryWriteMedia(ctx, plane.writeMediaReaders(catalog, tx), []MediaID{id}, filter, live)
	if err != nil {
		return nil, err
	}
	if _, ok := visible[id]; !ok {
		return nil, errPlaneMediaNotFound
	}
	if owner := ExpectedArtworkOwner(ctx); owner != "" {
		if err := checkArtworkOwnerLive(ctx, catalog, tx, plane, id, owner); err != nil {
			return nil, err
		}
	}
	if err := setMediaFieldLockTx(ctx, tx, id, field, locked, false); err != nil {
		return nil, err
	}
	if revertSlot != "" {
		if _, err := tx.ExecContext(ctx, `
			UPDATE artwork_candidate SET applied = 0 WHERE media_id = ? AND slot = ?
		`, id, revertSlot); err != nil {
			return nil, err
		}
	}
	if journal != nil {
		if err := journalArtworkRevert(ctx, catalog, tx, plane, id, revertSlot, journal); err != nil {
			return nil, err
		}
	}
	if hook := s.libraryWriteCommitHook; hook != nil {
		hook()
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return nil, err
	}
	return mediaFieldLocksFrom(ctx, plane.reader, id)
}

// journalArtworkRevert journals a revert only when the Library's flag, read
// under the catalog writer, still says plaintext, and records the journal's
// identity in the transaction that commits the clear.
func journalArtworkRevert(ctx context.Context, catalog, tx *sql.Tx, plane catalogPlane, id MediaID, slot string, journal func() (string, error)) error {
	var encrypted bool
	if err := catalog.QueryRowContext(ctx, "SELECT encrypted FROM library WHERE id = ?", plane.libraryID).Scan(&encrypted); err != nil {
		return err
	}
	if plane.encrypted || encrypted {
		return nil
	}
	revertID, err := journal()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO artwork_revert (media_id, slot, revert_id) VALUES (?, ?, ?)
		ON CONFLICT (media_id, slot) DO UPDATE SET revert_id = excluded.revert_id
	`, id, slot, revertID)
	return err
}

func clearLocalFieldLockTx(ctx context.Context, tx *sql.Tx, id MediaID, field string) error {
	mirror, fixed := lockMirror(field)
	if !fixed {
		held, err := mediaFieldHeldTx(ctx, tx, id, field)
		if err != nil {
			return err
		}
		if !held {
			return ValidationError("unknown lockable field")
		}
	}
	source, err := fieldProvenanceTx(ctx, tx, id, field)
	if err != nil || (source != MutationSourceLocal && source != MutationSourceManual) {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"DELETE FROM media_field_provenance WHERE media_id = ? AND field = ?", id, field); err != nil {
		return err
	}
	if mirror != "" {
		_, err = tx.ExecContext(ctx, mirror, boolInt(false), id)
	}
	return err
}

// Internal provenance binds a parser's marker to its Media across restarts.
const tagMarkerPrefix = "scan:tag-marker:"
const pendingTagPrefix = "scan:tag-pending:"

func setMediaFieldLockTx(ctx context.Context, tx *sql.Tx, id MediaID, field string, locked, onlyManual bool) error {
	mirror, fixed := lockMirror(field)
	if !fixed {
		held, err := mediaFieldHeldTx(ctx, tx, id, field)
		if err != nil {
			return err
		}
		if !held {
			return ValidationError("unknown lockable field")
		}
	}
	if onlyManual {
		// A stale clearLocks selection must preserve an already unlocked field's provenance.
		source, err := fieldProvenanceTx(ctx, tx, id, field)
		if err != nil || source != MutationSourceManual {
			return err
		}
	}
	var err error
	if locked {
		err = recordFieldProvenanceTx(ctx, tx, id, field, MutationSourceManual)
	} else {
		// Title and year are written before hydration. If unlocked in
		// between, only a new authoritative import can finish the refresh.
		if field == "title" || field == "year" {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO media_field_provenance(media_id, field, source)
				SELECT media_id, ? || substr(field, length(?) + 1), source
				FROM media_field_provenance
				WHERE media_id = ? AND field GLOB ? AND source = ?
				  AND EXISTS (SELECT 1 FROM media_field_provenance
				    WHERE media_id = ? AND field = ? AND source IN (?, ?))`,
				pendingTagPrefix, tagMarkerPrefix, id, tagMarkerPrefix+"*", MutationSourceScan,
				id, field, MutationSourceManual, MutationSourceLocal); err != nil {
				return err
			}
		}
		// Revisit the parser's completion marker without changing any
		// file facts. A locked marker itself remains authoritative.
		if !fixed || field == "title" || field == "year" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM media_field_int
                WHERE media_id = ? AND EXISTS (
                    SELECT 1 FROM media_field_provenance p
                    WHERE p.media_id = media_field_int.media_id
                      AND p.field = ? || media_field_int.field AND p.source = ?)
                AND EXISTS (SELECT 1 FROM media_field_provenance
                    WHERE media_id = ? AND field = ? AND source IN (?, ?))
                AND NOT EXISTS (SELECT 1 FROM media_field_provenance p
                    WHERE p.media_id = media_field_int.media_id AND p.field = media_field_int.field
                      AND p.source IN (?, ?, ?))`,
				id, tagMarkerPrefix, MutationSourceScan, id, field, MutationSourceManual, MutationSourceLocal,
				MutationSourceManual, MutationSourceLocal, MutationSourceOperator); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx,
			"DELETE FROM media_field_provenance WHERE media_id = ? AND field = ?", id, field)
	}
	if err != nil {
		return err
	}
	if locked {
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO media_field_provenance(media_id, field, source) VALUES (?, ?, ?)`,
			id, userLockPrefix+field, MutationSourceScan)
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM media_field_provenance WHERE media_id = ? AND field = ?`, id, userLockPrefix+field)
	}
	if err != nil {
		return err
	}
	if mirror != "" {
		_, err = tx.ExecContext(ctx, mirror, boolInt(locked), id)
	}
	return err
}

// mediaFieldHeldTx reports whether a plugin-declared field holds a value or a
// provenance record on the Media, which makes it lockable by name.
func mediaFieldHeldTx(ctx context.Context, tx *sql.Tx, id MediaID, field string) (bool, error) {
	tables := append([]string{"media_field_provenance"}, mediaFieldTables...)
	for _, table := range tables {
		var one int
		err := tx.QueryRowContext(ctx,
			"SELECT 1 FROM "+table+" WHERE media_id = ? AND field = ? LIMIT 1", id, field).Scan(&one)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	return false, nil
}

// mediaFieldLocksFrom reads the lock set from one catalog plane without
// re-checking visibility — the caller already gated. Held under s.mu.RLock.
func mediaFieldLocksFrom(ctx context.Context, db *sql.DB, id MediaID) ([]MediaFieldLock, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT field, source FROM media_field_provenance WHERE media_id = ? AND source IN (?, ?) ORDER BY field",
		id, string(MutationSourceManual), string(MutationSourceLocal))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	locked := map[string]bool{}
	local := map[string]bool{}
	var order []string
	for rows.Next() {
		var field, source string
		if err := rows.Scan(&field, &source); err != nil {
			return nil, err
		}
		locked[field] = true
		local[field] = source == string(MutationSourceLocal)
		order = append(order, field)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	locks := make([]MediaFieldLock, 0, len(lockableFields)+len(order))
	for _, f := range lockableFields {
		locks = append(locks, MediaFieldLock{Field: f.Field, Locked: locked[f.Field], Local: local[f.Field]})
	}
	for _, field := range order {
		if _, fixed := lockMirror(field); !fixed {
			locks = append(locks, MediaFieldLock{Field: field, Locked: true, Local: local[field]})
		}
	}
	return locks, nil
}
