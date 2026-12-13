package store

import (
	"cmp"
	"container/heap"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/beamfall/core/internal/serverrole"
)

const (
	ActivitySetMediaRelation    = "media.relation.set"
	ActivityRemoveMediaRelation = "media.relation.remove"
)

// MediaRelationSnapshot carries the row values needed to recover a link.
type MediaRelationSnapshot struct {
	EntityID       EntityID          `json:"entityID"`
	LibraryID      LibraryID         `json:"libraryID"`
	Attributes     map[string]string `json:"attributes"`
	SortOrder      *int              `json:"sortOrder"`
	LockActivityID *string           `json:"lockActivityID"`
	LockedAtMS     *int64            `json:"lockedAtMS"`
	LockOne        bool              `json:"lockOne"`
}

// MediaRelationChange describes the affected rows under one relation name.
// A many-valued set or a removal snapshots only the selected link.
type MediaRelationChange struct {
	MediaID  MediaID                 `json:"mediaID"`
	Relation string                  `json:"relation"`
	Before   []MediaRelationSnapshot `json:"before"`
	After    []MediaRelationSnapshot `json:"after"`
}

// SetOperatorMediaRelation resolves or creates the selected Entity and writes
// the lock and recovery record in the Media's catalog transaction.
func (s *Store) SetOperatorMediaRelation(ctx context.Context, relation EntityRelation, entity Entity, filter LibraryFilter, activity ActivityEntry) (EntityID, error) {
	activity.Action = ActivitySetMediaRelation
	return s.writeOperatorMediaRelation(ctx, relation, entity, filter, activity, false)
}

// RemoveOperatorMediaRelation removes a selected link and its lock.
func (s *Store) RemoveOperatorMediaRelation(ctx context.Context, relation EntityRelation, filter LibraryFilter, activity ActivityEntry) error {
	activity.Action = ActivityRemoveMediaRelation
	_, err := s.writeOperatorMediaRelation(ctx, relation, Entity{}, filter, activity, true)
	return err
}

func (s *Store) writeOperatorMediaRelation(ctx context.Context, relation EntityRelation, entity Entity, filter LibraryFilter, activity ActivityEntry, remove bool) (EntityID, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return "", err
	}
	if activity.OperationID == "" || relation.ToMediaID == "" || relation.Name == "" || relation.FromEntityID == "" {
		return "", ValidationError("missing relation write argument")
	}
	activity.MediaRelationChange = nil
	if err := validateActivityEntry(&activity); err != nil {
		return "", err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, relation.ToMediaID)
	if err != nil {
		return "", err
	}
	media, err := s.visibleMediaSQLFrom(ctx, plane.reader, relation.ToMediaID, filter)
	if err != nil {
		return "", err
	}
	activity.LibraryID = media.LibraryID
	activity.TargetType = "media"
	activity.TargetID = string(media.ID)
	if plane.encrypted {
		// The shared activity index holds only the opaque operation and
		// Library identifiers. Media and Entity IDs stay on the private plane.
		activity.TargetID = ""
	}
	if hook := s.operatorRelationWriteHook; hook != nil {
		hook()
	}
	gate, tx, release, err := s.beginCatalogPlaneWrite(ctx, plane)
	if err != nil {
		return "", err
	}
	defer release()
	live, err := s.liveLibraryWriteFilter(ctx, gate, filter)
	if err != nil {
		return "", err
	}
	visible, err := visibleLibraryWriteMedia(ctx, plane.writeMediaReaders(gate, tx), []MediaID{media.ID}, filter, live)
	if err != nil {
		return "", err
	}
	if current, ok := visible[media.ID]; !ok || current.LibraryID != media.LibraryID {
		return "", ValidationError("unknown media")
	}
	libraries, err := visibleLibraryIDsFrom(ctx, gate, live)
	if err != nil {
		return "", err
	}
	if entity.Title != "" {
		entity.LibraryID = media.LibraryID
		if err := s.resolveOperatorRelationEntityTx(ctx, tx, &entity); err != nil {
			return "", err
		}
		relation.FromEntityID = entity.ID
	}
	var kind string
	var libraryID LibraryID
	err = tx.QueryRowContext(ctx, `SELECT kind, library_id FROM entity WHERE id = ? AND trashed_at_ms IS NULL`,
		relation.FromEntityID).Scan(&kind, &libraryID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ValidationError("unknown entity")
	}
	if err != nil {
		return "", err
	}
	if !slices.Contains(libraries, libraryID) || (entity.Kind != "" && kind != entity.Kind) {
		return "", ValidationError("unknown entity")
	}

	all := relation.Cardinality == "one" && !remove
	before, err := mediaRelationSnapshotsTx(ctx, tx, relation, all)
	if err != nil {
		return "", err
	}
	// The selected Media authorizes replacing its whole single-valued link.
	// The recovery read applies visibility separately to each source Entity.
	if remove || all {
		if _, err := tx.ExecContext(ctx, `DELETE FROM entity_relation
			WHERE to_media_id = ? AND relation = ? AND (? OR from_entity_id = ?)`,
			media.ID, relation.Name, all, relation.FromEntityID); err != nil {
			return "", err
		}
	}
	if !remove {
		attributes, sortOrder, err := entityRelationRowValues(relation)
		if err != nil {
			return "", err
		}
		if err := insertMediaRelationTx(ctx, tx, relation, attributes, sortOrder); err != nil {
			return "", err
		}
		// Resolve the actor through the immutable ActivityEntry. The lock
		// holds an audit ID, so profile data is not copied into catalog rows.
		if _, err := tx.ExecContext(ctx, `UPDATE entity_relation
			SET operator_locked_at_ms = ?, operator_lock_activity_id = ?, operator_lock_one = ?
			WHERE to_media_id = ? AND relation = ? AND from_entity_id = ?`,
			timeToMillis(activity.OccurredAt), activity.OperationID, all, media.ID, relation.Name, relation.FromEntityID); err != nil {
			return "", err
		}
	}
	after, err := mediaRelationSnapshotsTx(ctx, tx, relation, all)
	if err != nil {
		return "", err
	}
	if err := recordMediaRelationActivityTx(ctx, tx, activity, relation, before, after); err != nil {
		return "", err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return "", err
	}
	release()
	// Activity publication can be retried after a restart. Its recovery data
	// was committed atomically with the change and stays on the owning plane.
	if err := s.publishMediaRelationActivityLocked(ctx, plane.writer, activity); err != nil {
		slog.Warn("operator relation activity publication deferred", "error", err)
	}
	return relation.FromEntityID, nil
}

func (s *Store) resolveOperatorRelationEntityTx(ctx context.Context, tx *sql.Tx, entity *Entity) error {
	// The catalog writer serializes the lookup and creation, even when two
	// requests supply different spellings of the same normalized name.
	folded := FoldEntityTitle(entity.Title)
	if folded == "" {
		return s.ensureEntityTx(ctx, tx, *entity)
	}
	existing, err := foldEqualRows(ctx, tx, folded, entity.LibraryID, entity.Kind, `
		SELECT rowid, id, title FROM entity
		WHERE library_id = ? AND kind = ? AND trashed_at_ms IS NULL ORDER BY rowid
	`, entity.LibraryID, entity.Kind)
	if err != nil {
		return err
	}
	if len(existing) != 0 {
		entity.ID = existing[0].ID
		return nil
	}
	return s.ensureEntityTx(ctx, tx, *entity)
}

func mediaRelationSnapshotsTx(ctx context.Context, tx *sql.Tx, relation EntityRelation, all bool) ([]MediaRelationSnapshot, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT r.from_entity_id, e.library_id, r.attributes, r.sort_order,
		       r.operator_lock_activity_id, r.operator_locked_at_ms, r.operator_lock_one
		FROM entity_relation r JOIN entity e ON e.id = r.from_entity_id
		WHERE r.to_media_id = ? AND r.relation = ? AND (? OR r.from_entity_id = ?)
		ORDER BY r.from_entity_id
	`, relation.ToMediaID, relation.Name, all, relation.FromEntityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MediaRelationSnapshot{}
	for rows.Next() {
		var row MediaRelationSnapshot
		var attributes sql.NullString
		if err := rows.Scan(&row.EntityID, &row.LibraryID, &attributes, &row.SortOrder, &row.LockActivityID, &row.LockedAtMS, &row.LockOne); err != nil {
			return nil, err
		}
		row.Attributes, err = decodeRelationAttributes(attributes)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func recordMediaRelationActivityTx(ctx context.Context, tx *sql.Tx, activity ActivityEntry, relation EntityRelation, before, after []MediaRelationSnapshot) error {
	prior, err := json.Marshal(before)
	if err != nil {
		return err
	}
	next, err := json.Marshal(after)
	if err != nil {
		return err
	}
	pending, err := json.Marshal(activity)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO media_relation_activity(operation_id, media_id, relation, before_rows, after_rows, pending_activity)
		VALUES (?, ?, ?, ?, ?, ?)
	`, activity.OperationID, relation.ToMediaID, relation.Name, string(prior), string(next), string(pending))
	return err
}

func (s *Store) publishMediaRelationActivityLocked(ctx context.Context, writer *sql.DB, activity ActivityEntry) error {
	if err := appendActivitySQL(ctx, s.eventsW, activity); err != nil {
		return err
	}
	_, err := writer.ExecContext(ctx, `UPDATE media_relation_activity SET pending_activity = NULL WHERE operation_id = ?`, activity.OperationID)
	return err
}

func (s *Store) flushMediaRelationActivityLocked(ctx context.Context) error {
	if err := s.flushMediaRelationPlaneLocked(ctx, s.catalogR, s.catalogW); err != nil {
		return err
	}
	for id, db := range s.encryptedDBs {
		if reader := s.encryptedMediaReaderLocked(id); reader != nil {
			if err := s.flushMediaRelationPlaneLocked(ctx, reader, db.writer); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) flushMediaRelationPlaneLocked(ctx context.Context, reader rowsQueryer, writer *sql.DB) error {
	rows, err := reader.QueryContext(ctx, `SELECT operation_id, pending_activity FROM media_relation_activity WHERE pending_activity IS NOT NULL AND pending_activity NOT LIKE 'poisoned:%' ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var entries []ActivityEntry
	type poisoned struct{ operationID, raw string }
	var bad []poisoned
	for rows.Next() {
		var operationID, raw string
		var entry ActivityEntry
		if err := rows.Scan(&operationID, &raw); err != nil {
			return err
		}
		invalid := json.Unmarshal([]byte(raw), &entry)
		if invalid == nil {
			check := entry
			invalid = validateActivityEntry(&check)
		}
		if invalid != nil {
			slog.Warn("media relation activity row quarantined", "operation_id", operationID, "error", invalid)
			bad = append(bad, poisoned{operationID, raw})
			continue
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_ = rows.Close()
	for _, row := range bad {
		if _, err := writer.ExecContext(ctx, `UPDATE media_relation_activity SET pending_activity = ? WHERE operation_id = ?`, poisonedActivityPrefix+row.raw, row.operationID); err != nil {
			return err
		}
	}
	for _, entry := range entries {
		if err := s.publishMediaRelationActivityLocked(ctx, writer, entry); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) loadMediaRelationActivityLocked(ctx context.Context, entry *ActivityEntry, visible []LibraryID) error {
	if entry.Action != ActivitySetMediaRelation && entry.Action != ActivityRemoveMediaRelation {
		return nil
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, entry.LibraryID)
	if err != nil {
		// A sealed encrypted library's recovery payload is unavailable.
		if errors.Is(err, ErrEncryptedLibraryDBDisabled) {
			return nil
		}
		return err
	}
	var change MediaRelationChange
	var before, after string
	err = plane.reader.QueryRowContext(ctx, `
		SELECT media_id, relation, before_rows, after_rows FROM media_relation_activity WHERE operation_id = ?
	`, entry.OperationID).Scan(&change.MediaID, &change.Relation, &before, &after)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(before), &change.Before); err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(after), &change.After); err != nil {
		return err
	}
	hidden := func(row MediaRelationSnapshot) bool { return !slices.Contains(visible, row.LibraryID) }
	change.Before = slices.DeleteFunc(change.Before, hidden)
	change.After = slices.DeleteFunc(change.After, hidden)
	entry.MediaRelationChange = &change
	return nil
}

// SearchEntitiesByName returns a deterministic name-prefix page across the
// caller's visible Libraries, including unsealed private catalogs.
func (s *Store) SearchEntitiesByName(ctx context.Context, filter LibraryFilter, kind, prefix string, limit int) ([]Entity, error) {
	limit = min(50, limit)
	if limit <= 0 {
		limit = 50
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return nil, err
	}
	var public []LibraryID
	type entityNamePlane struct {
		reader    *sql.DB
		libraries []LibraryID
	}
	planes := make([]entityNamePlane, 0, len(libraries))
	for _, library := range libraries {
		if !libraryVisible(library, filter) {
			continue
		}
		if !library.Encrypted {
			public = append(public, library.ID)
			continue
		}
		db := s.encryptedDBs[library.ID]
		if db == nil || db.state != "unsealed-registered" || db.reader == nil {
			continue
		}
		planes = append(planes, entityNamePlane{reader: db.reader, libraries: []LibraryID{library.ID}})
	}
	if len(public) > 0 {
		planes = append(planes, entityNamePlane{reader: s.catalogR, libraries: public})
	}
	if len(planes) == 0 {
		return []Entity{}, err
	}
	if err := validateSearchPartitionCount(len(planes)); err != nil {
		return nil, err
	}
	pattern := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(prefix) + "%"
	queries := make([]searchPlaneQuery[Entity], 0, len(planes))
	for _, plane := range planes {
		db, ids := plane.reader, append([]LibraryID(nil), plane.libraries...)
		if len(ids) > entityNameMergeLibraries {
			queries = append(queries, newEntityNameMergeQuery(db, ids, kind, pattern))
			continue
		}
		queries = append(queries, func(queryCtx context.Context, offset, window int) (searchPlanePage[Entity], error) {
			statement, args := entityNameWindow(ids, kind, pattern, window, offset)
			rows, err := db.QueryContext(queryCtx, statement, args...)
			if err != nil {
				return searchPlanePage[Entity]{}, err
			}
			matches, err := scanEntities(rows)
			return searchPlanePage[Entity]{Rows: matches, Scanned: len(matches)}, err
		})
	}
	keep := func(byPlane [][]Entity, saturated []int) []int {
		var merged []Entity
		for _, planeRows := range byPlane {
			merged = append(merged, planeRows...)
		}
		if len(merged) < limit {
			return saturated
		}
		slices.SortFunc(merged, compareEntitySearchOrder)
		cutoff := merged[limit-1]
		needed := saturated[:0]
		for _, plane := range saturated {
			planeRows := byPlane[plane]
			if len(planeRows) > 0 && compareEntitySearchOrder(planeRows[len(planeRows)-1], cutoff) < 0 {
				needed = append(needed, plane)
			}
		}
		return needed
	}
	// Every plane is already ordered by the final comparator, so its first
	// limit rows are sufficient to choose the global first limit rows. Preserve
	// that window per plane when it fits under the global candidate ceiling.
	budget := searchPerPlaneBudget(limit, len(queries))
	byPlane, err := adaptiveSearchFanout(ctx, budget, queries, keep)
	if err != nil {
		return nil, err
	}
	entities := []Entity{}
	for _, matches := range byPlane {
		entities = append(entities, matches...)
	}
	slices.SortFunc(entities, compareEntitySearchOrder)
	entities = entities[:min(limit, len(entities))]
	return entities, nil
}

const (
	entityNameMergeLibraries = 32
	entityNameMergeRefill    = 32
)

// entityNameWindow merges the ordered Library-local index streams that share
// one physical catalog. Keeping public Libraries in one query avoids one
// query preparation, connection checkout, and fanout job per Library while
// preserving the exact global title/ID/Library order. Callers pass at most
// entityNameMergeLibraries Libraries so SQLite always uses bounded UNION
// branches and never falls back to a global IN-list sort.
func entityNameWindow(libraries []LibraryID, kind, pattern string, window, offset int) (string, []any) {
	const selectFrom = `SELECT id, library_id, kind, title FROM entity WHERE library_id = ? AND kind = ? AND title LIKE ? ESCAPE '\' AND trashed_at_ms IS NULL`
	const order = ` ORDER BY title COLLATE NOCASE, id, library_id LIMIT ? OFFSET ?`
	branches := make([]string, len(libraries))
	args := make([]any, 0, len(libraries)*3+2)
	for i, library := range libraries {
		branches[i] = selectFrom
		args = append(args, library, kind, pattern)
	}
	return strings.Join(branches, " UNION ALL ") + order, append(args, window, offset)
}

// entityNameLibraryChunks keeps each compound SELECT below both SQLite's
// compound-term and bind-variable ceilings. The copies make a query's stream
// state independent of the caller's Library slice.
func entityNameLibraryChunks(libraries []LibraryID) [][]LibraryID {
	chunks := make([][]LibraryID, 0, (len(libraries)+entityNameMergeLibraries-1)/entityNameMergeLibraries)
	for len(libraries) > 0 {
		width := min(entityNameMergeLibraries, len(libraries))
		chunks = append(chunks, append([]LibraryID(nil), libraries[:width]...))
		libraries = libraries[width:]
	}
	return chunks
}

type entityNameChunk struct {
	libraries []LibraryID
	offset    int
	buffer    []Entity
	exhausted bool
}

// entityNameMergeQuery is one physical catalog-plane query backed by bounded
// ordered index streams. It retains each stream's cursor across adaptive
// fanout rounds, reads one head per chunk, and advances only streams that can
// contribute to the requested global page.
type entityNameMergeQuery struct {
	db            *sql.DB
	kind, pattern string
	chunks        []entityNameChunk
	emitted       int
}

func newEntityNameMergeQuery(db *sql.DB, libraries []LibraryID, kind, pattern string) searchPlaneQuery[Entity] {
	query := &entityNameMergeQuery{db: db, kind: kind, pattern: pattern}
	for _, libraries := range entityNameLibraryChunks(libraries) {
		query.chunks = append(query.chunks, entityNameChunk{libraries: libraries})
	}
	return query.page
}

func (q *entityNameMergeQuery) page(ctx context.Context, offset, window int) (searchPlanePage[Entity], error) {
	if offset != q.emitted {
		return searchPlanePage[Entity]{}, fmt.Errorf("entity name merge offset %d does not follow %d emitted rows", offset, q.emitted)
	}
	if window <= 0 {
		return searchPlanePage[Entity]{}, nil
	}
	queue := entityNameHeap{}
	for i := range q.chunks {
		if len(q.chunks[i].buffer) == 0 && !q.chunks[i].exhausted {
			if err := q.fill(ctx, i, 1); err != nil {
				return searchPlanePage[Entity]{}, err
			}
		}
		if len(q.chunks[i].buffer) > 0 {
			heap.Push(&queue, entityNameHeapItem{entity: q.chunks[i].buffer[0], chunk: i})
		}
	}
	out := make([]Entity, 0, window)
	for len(out) < window && queue.Len() > 0 {
		item := heap.Pop(&queue).(entityNameHeapItem)
		chunk := &q.chunks[item.chunk]
		out = append(out, item.entity)
		chunk.buffer = chunk.buffer[1:]
		q.emitted++
		if len(chunk.buffer) == 0 && !chunk.exhausted && len(out) < window {
			if err := q.fill(ctx, item.chunk, min(entityNameMergeRefill, window-len(out))); err != nil {
				return searchPlanePage[Entity]{}, err
			}
		}
		if len(chunk.buffer) > 0 {
			heap.Push(&queue, entityNameHeapItem{entity: chunk.buffer[0], chunk: item.chunk})
		}
	}
	return searchPlanePage[Entity]{Rows: out, Scanned: len(out)}, nil
}

func (q *entityNameMergeQuery) fill(ctx context.Context, chunkIndex, window int) error {
	chunk := &q.chunks[chunkIndex]
	statement, args := entityNameWindow(chunk.libraries, q.kind, q.pattern, window, chunk.offset)
	rows, err := q.db.QueryContext(ctx, statement, args...)
	if err != nil {
		return err
	}
	matches, err := scanEntities(rows)
	if err != nil {
		return err
	}
	chunk.offset += len(matches)
	chunk.buffer = append(chunk.buffer, matches...)
	chunk.exhausted = len(matches) < window
	return nil
}

type entityNameHeapItem struct {
	entity Entity
	chunk  int
}

type entityNameHeap []entityNameHeapItem

func (h entityNameHeap) Len() int { return len(h) }
func (h entityNameHeap) Less(i, j int) bool {
	return compareEntitySearchOrder(h[i].entity, h[j].entity) < 0
}
func (h entityNameHeap) Swap(i, j int)   { h[i], h[j] = h[j], h[i] }
func (h *entityNameHeap) Push(value any) { *h = append(*h, value.(entityNameHeapItem)) }
func (h *entityNameHeap) Pop() any {
	prior := *h
	last := prior[len(prior)-1]
	*h = prior[:len(prior)-1]
	return last
}

func compareEntitySearchOrder(a, b Entity) int {
	if byTitle := compareSQLiteNoCase(a.Title, b.Title); byTitle != 0 {
		return byTitle
	}
	if byID := cmp.Compare(a.ID, b.ID); byID != 0 {
		return byID
	}
	// Separate encrypted planes can legitimately carry the same plugin-derived
	// Entity ID. Keep both and make their otherwise-equal merge deterministic.
	return cmp.Compare(a.LibraryID, b.LibraryID)
}

func compareSQLiteNoCase(a, b string) int {
	for i := 0; i < min(len(a), len(b)); i++ {
		left, right := a[i], b[i]
		if left >= 'A' && left <= 'Z' {
			left += 'a' - 'A'
		}
		if right >= 'A' && right <= 'Z' {
			right += 'a' - 'A'
		}
		if left != right {
			return cmp.Compare(left, right)
		}
	}
	return cmp.Compare(len(a), len(b))
}
