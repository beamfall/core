package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var ErrCollectionNotFound = errors.New("collection not found")

// ErrCollectionReadOnly is returned when a viewer edits a private Collection
// it sees only through a share (CORE-2988): shares grant reads, never edits.
var ErrCollectionReadOnly = errors.New("collection is shared read-only")

type CollectionID string

type Collection struct {
	ID        CollectionID
	LibraryID LibraryID
	ParentID  CollectionID
	Name      string
	SortOrder int
	TrashedAt *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	// MemberCount is the raw storage count of collection_media rows, unfiltered
	// by Reveal/Sealed visibility. For the client-visible count that excludes
	// inaccessible/Sealed members (ADR-0098 area 4), use the length of
	// ResolveCollectionMembers with the caller's LibraryFilter.
	MemberCount int
	// OwnerProfileID, when set, makes this a private Collection (CORE-2992):
	// only that Profile edits it, and only it and the grantees of its shares
	// (CORE-2988) see or list it. Empty is the household Collection every
	// Profile with the Library sees.
	OwnerProfileID ProfileID
	// CoverMediaID is the member chosen as the cover, or empty. It is raw
	// storage: readers expose it only when the member is visible to them
	// (VisibleCollectionCover).
	CoverMediaID MediaID
}

// Private reports whether the Collection belongs to one Profile.
func (c Collection) Private() bool { return c.OwnerProfileID != "" }

// collectionViewable reports whether a viewer may see the Collection at all,
// the one predicate every filtered Collection read goes through (CORE-2988).
// A household Collection is visible to everyone with the Library. A private
// one is visible to its owner and to a Profile it is shared with; a shared
// screen sees it only when it is shared to Ambient, and an Ambient read from a
// Profile's own Device (PersonalScreen) also needs that Profile to be the
// owner or a grantee. A filter without a viewer
// never sees a private Collection. collectionVisibilitySQL is the same rule
// for list queries and must stay in step.
func collectionViewable(ctx context.Context, reader rowsQueryer, c Collection, filter LibraryFilter) (bool, error) {
	if c.OwnerProfileID == "" {
		return true, nil
	}
	if filter.ViewerProfileID == "" {
		return false, nil
	}
	if !filter.SharedScreen && c.OwnerProfileID == filter.ViewerProfileID {
		return true, nil
	}
	if !filter.SharedScreen {
		return collectionShareExists(ctx, reader, c.ID, collectionShareProfile, filter.ViewerProfileID)
	}
	ambient, err := collectionShareExists(ctx, reader, c.ID, collectionShareAmbient, "")
	if err != nil || !ambient || !filter.PersonalScreen {
		return ambient, err
	}
	// An Ambient queue on a Profile's own Device also needs that Profile's
	// own access to the album.
	if c.OwnerProfileID == filter.ViewerProfileID {
		return true, nil
	}
	return collectionShareExists(ctx, reader, c.ID, collectionShareProfile, filter.ViewerProfileID)
}

func collectionShareExists(ctx context.Context, reader rowsQueryer, id CollectionID, kind string, grantee ProfileID) (bool, error) {
	rows, err := reader.QueryContext(ctx, `
		SELECT 1 FROM collection_share
		WHERE collection_id = ? AND grantee_kind = ? AND grantee_profile_id = ?
	`, id, kind, grantee)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	found := rows.Next()
	return found, rows.Err()
}

// collectionVisibilitySQL is collectionViewable as a WHERE term over the
// collection alias c, for list queries.
func collectionVisibilitySQL(filter LibraryFilter) (string, []any) {
	switch {
	case filter.ViewerProfileID == "":
		return "c.owner_profile_id IS NULL", nil
	case filter.SharedScreen && filter.PersonalScreen:
		return `(c.owner_profile_id IS NULL OR (EXISTS (
			SELECT 1 FROM collection_share s
			WHERE s.collection_id = c.id AND s.grantee_kind = 'ambient') AND (c.owner_profile_id = ? OR EXISTS (
			SELECT 1 FROM collection_share s
			WHERE s.collection_id = c.id AND s.grantee_kind = 'profile' AND s.grantee_profile_id = ?))))`,
			[]any{filter.ViewerProfileID, filter.ViewerProfileID}
	case filter.SharedScreen:
		return `(c.owner_profile_id IS NULL OR EXISTS (
			SELECT 1 FROM collection_share s
			WHERE s.collection_id = c.id AND s.grantee_kind = 'ambient'))`, nil
	default:
		return `(c.owner_profile_id IS NULL OR c.owner_profile_id = ? OR EXISTS (
			SELECT 1 FROM collection_share s
			WHERE s.collection_id = c.id AND s.grantee_kind = 'profile' AND s.grantee_profile_id = ?))`,
			[]any{filter.ViewerProfileID, filter.ViewerProfileID}
	}
}

type CollectionMember struct {
	CollectionID CollectionID
	MediaID      MediaID
	SortOrder    int
	AddedAt      time.Time
}

type CollectionPatch struct {
	Name         *string
	ParentID     *CollectionID
	MoveToRoot   bool
	SortOrder    *int
	IncludeTrash bool
	// CoverMediaID sets the cover to a current member; ClearCover removes it.
	CoverMediaID *MediaID
	ClearCover   bool
}

// Collections lists a Library's household Collections. Private Collections
// are never listed here; CollectionsForViewer adds the ones the viewer sees.
func (s *Store) Collections(ctx context.Context, libraryID LibraryID, includeTrashed bool) ([]Collection, error) {
	return s.collections(ctx, libraryID, LibraryFilter{}, includeTrashed)
}

// CollectionsForViewer lists a Library's household Collections plus the
// private Collections the filter's viewer may see: its own and those shared
// with it (CORE-2992, CORE-2988). The caller checks Library visibility.
func (s *Store) CollectionsForViewer(ctx context.Context, libraryID LibraryID, filter LibraryFilter, includeTrashed bool) ([]Collection, error) {
	return s.collections(ctx, libraryID, filter, includeTrashed)
}

func (s *Store) collections(ctx context.Context, libraryID LibraryID, filter LibraryFilter, includeTrashed bool) ([]Collection, error) {
	if libraryID == "" {
		return nil, ValidationError("library ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if errors.Is(err, ErrEncryptedLibraryDBDisabled) {
		// A Sealed Library's Collections stay in its sealed plane.
		return []Collection{}, nil
	}
	if err != nil {
		return nil, err
	}
	visibility, visibilityArgs := collectionVisibilitySQL(filter)
	where := "WHERE c.library_id = ? AND " + visibility
	args := append([]any{libraryID}, visibilityArgs...)
	if !includeTrashed {
		where += " AND c.trashed_at_ms IS NULL"
	}
	// #nosec G202 -- only fixed visibility clauses are interpolated; every value is bound.
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT c.id, c.library_id, c.parent_id, c.name, c.sort_order, c.trashed_at_ms,
		       c.created_at_ms, c.updated_at_ms, COUNT(cm.media_id),
		       c.owner_profile_id, c.cover_media_id
		FROM collection c
		LEFT JOIN collection_media cm ON cm.collection_id = c.id
		`+where+`
		GROUP BY c.id
		ORDER BY COALESCE(c.parent_id, ''), c.sort_order, c.name COLLATE NOCASE, c.id
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Collection
	for rows.Next() {
		c, err := scanCollection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if out == nil {
		out = []Collection{}
	}
	return out, rows.Err()
}

func (s *Store) CollectionByID(ctx context.Context, id CollectionID, includeTrash bool) (Collection, error) {
	if id == "" {
		return Collection{}, ValidationError("id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Collection{}, err
	}
	return s.collectionByIDLocked(ctx, id, includeTrash)
}

func (s *Store) CreateCollection(ctx context.Context, c Collection, now time.Time) (Collection, error) {
	c.Name = strings.TrimSpace(c.Name)
	if c.LibraryID == "" {
		return Collection{}, ValidationError("library ID is required")
	}
	if c.Name == "" {
		return Collection{}, ValidationError("name is required")
	}
	id, err := randomCollectionID()
	if err != nil {
		return Collection{}, err
	}
	c.ID = id
	c.CreatedAt = now.UTC()
	c.UpdatedAt = c.CreatedAt
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Collection{}, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, c.LibraryID)
	if err != nil {
		return Collection{}, err
	}
	if c.ParentID != "" {
		parent, err := s.collectionInPlaneLocked(ctx, plane, c.ParentID, false)
		if err != nil {
			return Collection{}, ErrCollectionNotFound
		}
		if parent.LibraryID != c.LibraryID {
			return Collection{}, ValidationError("parent collection must be in the same library")
		}
		if parent.OwnerProfileID != c.OwnerProfileID {
			// A private Collection never nests under another owner's tree,
			// and a household one never under a private parent.
			return Collection{}, ErrCollectionNotFound
		}
	}
	if c.SortOrder == 0 {
		order, err := nextCollectionSortOrder(ctx, plane.reader, c.LibraryID, c.ParentID)
		if err != nil {
			return Collection{}, err
		}
		c.SortOrder = order
	}
	_, err = plane.writer.ExecContext(ctx, `
		INSERT INTO collection (id, library_id, parent_id, name, sort_order, created_at_ms, updated_at_ms, owner_profile_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, c.ID, c.LibraryID, nullString(string(c.ParentID)), c.Name, c.SortOrder, c.CreatedAt.UnixMilli(), c.UpdatedAt.UnixMilli(), nullString(string(c.OwnerProfileID)))
	if err != nil {
		return Collection{}, err
	}
	return s.collectionInPlaneLocked(ctx, plane, c.ID, true)
}

// ImportCollectionSnapshot creates an imported static Collection and fills its
// ordered membership gaps in one transaction. The caller supplies a stable ID
// derived from the source collection identity. Replays preserve existing
// collection fields and memberships, adding only missing source members per
// ADR-0037/ADR-0178's additive-only import rule.
func (s *Store) ImportCollectionSnapshot(ctx context.Context, c Collection, members []MediaID, now time.Time) (Collection, error) {
	c.Name = strings.TrimSpace(c.Name)
	if c.ID == "" {
		return Collection{}, ValidationError("id is required")
	}
	if c.LibraryID == "" {
		return Collection{}, ValidationError("library ID is required")
	}
	if c.Name == "" {
		return Collection{}, ValidationError("name is required")
	}
	seen := make(map[MediaID]bool, len(members))
	for _, id := range members {
		if id == "" {
			return Collection{}, ValidationError("media ID is required")
		}
		if seen[id] {
			return Collection{}, ValidationError("duplicate collection media is not supported")
		}
		seen[id] = true
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Collection{}, err
	}
	// An Encrypted Library's Collection and members are written to its own
	// plane, where its Media live (CORE-0768).
	plane, err := s.catalogPlaneForLibraryLocked(ctx, c.LibraryID)
	if err != nil {
		return Collection{}, err
	}
	tx, err := plane.writer.BeginTx(ctx, nil)
	if err != nil {
		return Collection{}, err
	}
	defer tx.Rollback()

	existingMembers := make(map[MediaID]bool, len(members))
	for start := 0; start < len(members); start += bulkWriteChunkSize {
		chunk := members[start:min(start+bulkWriteChunkSize, len(members))]
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, c.ID)
		for i, id := range chunk {
			placeholders[i] = "?"
			args = append(args, id)
		}
		//nolint:gosec // G202: placeholders is generated only from the bounded member-ID batch length; all IDs are bound via args.
		rows, err := tx.QueryContext(ctx, `
			SELECT m.id, m.library_id, EXISTS (
				SELECT 1 FROM collection_media cm
				WHERE cm.collection_id = ? AND cm.media_id = m.id
			)
			FROM media m
			WHERE m.id IN (`+strings.Join(placeholders, ", ")+`)
		`, args...)
		if err != nil {
			return Collection{}, err
		}
		found := 0
		for rows.Next() {
			var id MediaID
			var libraryID LibraryID
			var membershipExists int
			if err := rows.Scan(&id, &libraryID, &membershipExists); err != nil {
				_ = rows.Close()
				return Collection{}, err
			}
			if libraryID != c.LibraryID {
				_ = rows.Close()
				return Collection{}, ValidationError("collection media must be in the same library")
			}
			existingMembers[id] = membershipExists != 0
			found++
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return Collection{}, err
		}
		if err := rows.Close(); err != nil {
			return Collection{}, err
		}
		if found != len(chunk) {
			return Collection{}, ValidationError("media not found")
		}
	}

	var existingLibrary LibraryID
	err = tx.QueryRowContext(ctx, `SELECT library_id FROM collection WHERE id = ?`, c.ID).Scan(&existingLibrary)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(MAX(sort_order), 0) + 1
			FROM collection
			WHERE library_id = ? AND parent_id IS NULL
		`, c.LibraryID).Scan(&c.SortOrder); err != nil {
			return Collection{}, err
		}
		c.CreatedAt = now.UTC()
		c.UpdatedAt = c.CreatedAt
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO collection (id, library_id, parent_id, name, sort_order, created_at_ms, updated_at_ms)
			VALUES (?, ?, NULL, ?, ?, ?, ?)
		`, c.ID, c.LibraryID, c.Name, c.SortOrder, c.CreatedAt.UnixMilli(), c.UpdatedAt.UnixMilli()); err != nil {
			return Collection{}, err
		}
	case err != nil:
		return Collection{}, err
	case existingLibrary != c.LibraryID:
		return Collection{}, ValidationError("collection belongs to a different library")
	}

	created := errors.Is(err, sql.ErrNoRows)
	membershipChanged := false
	nowMS := now.UTC().UnixMilli()
	var nextMemberSortOrder int
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(sort_order), -1) + 1
		FROM collection_media
		WHERE collection_id = ?
	`, c.ID).Scan(&nextMemberSortOrder); err != nil {
		return Collection{}, err
	}
	for start := 0; start < len(members); start += bulkWriteChunkSize {
		chunk := members[start:min(start+bulkWriteChunkSize, len(members))]
		placeholders := make([]string, 0, len(chunk))
		args := make([]any, 0, len(chunk)*4)
		for _, id := range chunk {
			if existingMembers[id] {
				continue
			}
			placeholders = append(placeholders, "(?, ?, ?, ?)")
			args = append(args, c.ID, id, nextMemberSortOrder, nowMS)
			nextMemberSortOrder++
		}
		if len(placeholders) == 0 {
			continue
		}
		//nolint:gosec // G202: the concatenation is only joined literal "(?, ?, ?, ?)" placeholder groups; all values are bound via args.
		result, err := tx.ExecContext(ctx, `
			INSERT INTO collection_media (collection_id, media_id, sort_order, added_at_ms)
			VALUES `+strings.Join(placeholders, ", ")+`
			ON CONFLICT (collection_id, media_id) DO NOTHING`,
			args...)
		if err != nil {
			return Collection{}, err
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return Collection{}, err
		}
		membershipChanged = membershipChanged || inserted > 0
	}
	if !created && membershipChanged {
		if _, err := tx.ExecContext(ctx, `UPDATE collection SET updated_at_ms = ? WHERE id = ?`, nowMS, c.ID); err != nil {
			return Collection{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Collection{}, err
	}
	return s.collectionInPlaneLocked(ctx, plane, c.ID, true)
}

func (s *Store) UpdateCollection(ctx context.Context, id CollectionID, patch CollectionPatch, now time.Time) (Collection, error) {
	if id == "" {
		return Collection{}, ValidationError("id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Collection{}, err
	}
	plane, err := s.collectionPlaneLocked(ctx, id)
	if err != nil {
		return Collection{}, err
	}
	current, err := s.collectionInPlaneLocked(ctx, plane, id, patch.IncludeTrash)
	if err != nil {
		return Collection{}, err
	}
	name := current.Name
	if patch.Name != nil {
		name = strings.TrimSpace(*patch.Name)
		if name == "" {
			return Collection{}, ValidationError("name is required")
		}
	}
	parent := current.ParentID
	if patch.MoveToRoot {
		parent = ""
	}
	if patch.ParentID != nil {
		parent = *patch.ParentID
	}
	if parent == id {
		return Collection{}, ValidationError("collection cannot parent itself")
	}
	// Only a move needs a live parent: a child of a trashed Collection stays
	// listed, and can still be renamed, reordered and given a cover.
	if parent != "" && parent != current.ParentID {
		parentRow, err := s.collectionInPlaneLocked(ctx, plane, parent, false)
		if err != nil {
			return Collection{}, ErrCollectionNotFound
		}
		if parentRow.LibraryID != current.LibraryID {
			return Collection{}, ValidationError("parent collection must be in the same library")
		}
		if parentRow.OwnerProfileID != current.OwnerProfileID {
			return Collection{}, ErrCollectionNotFound
		}
		descendant, err := collectionDescendant(ctx, plane.reader, parent, id)
		if err != nil {
			return Collection{}, err
		}
		if descendant {
			return Collection{}, ValidationError("collection cannot parent itself through a descendant")
		}
	}
	sortOrder := current.SortOrder
	if patch.SortOrder != nil {
		sortOrder = *patch.SortOrder
	}
	cover := current.CoverMediaID
	if patch.ClearCover {
		cover = ""
	}
	if patch.CoverMediaID != nil && *patch.CoverMediaID != "" {
		member, err := collectionHasMember(ctx, plane.reader, id, *patch.CoverMediaID)
		if err != nil {
			return Collection{}, err
		}
		if !member {
			return Collection{}, ValidationError("cover must be a collection member")
		}
		cover = *patch.CoverMediaID
	}
	updated := now.UTC()
	_, err = plane.writer.ExecContext(ctx, `
		UPDATE collection
		SET name = ?, parent_id = ?, sort_order = ?, cover_media_id = ?, updated_at_ms = ?
		WHERE id = ?
	`, name, nullString(string(parent)), sortOrder, nullString(string(cover)), updated.UnixMilli(), id)
	if err != nil {
		return Collection{}, err
	}
	return s.collectionInPlaneLocked(ctx, plane, id, true)
}

func (s *Store) TrashCollection(ctx context.Context, id CollectionID, now time.Time) (Collection, error) {
	return s.setCollectionTrash(ctx, id, true, now)
}

func (s *Store) RestoreCollection(ctx context.Context, id CollectionID, now time.Time) (Collection, error) {
	return s.setCollectionTrash(ctx, id, false, now)
}

func (s *Store) setCollectionTrash(ctx context.Context, id CollectionID, trashed bool, now time.Time) (Collection, error) {
	if id == "" {
		return Collection{}, ValidationError("id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Collection{}, err
	}
	plane, err := s.collectionPlaneLocked(ctx, id)
	if err != nil {
		return Collection{}, err
	}
	var trashedAt any
	updated := now.UTC()
	if trashed {
		trashedAt = updated.UnixMilli()
	}
	_, err = plane.writer.ExecContext(ctx, `
		UPDATE collection SET trashed_at_ms = ?, updated_at_ms = ? WHERE id = ?
	`, trashedAt, updated.UnixMilli(), id)
	if err != nil {
		return Collection{}, err
	}
	return s.collectionInPlaneLocked(ctx, plane, id, true)
}

// ResolveCollectionMembers returns the ordered static membership of a Collection
// with Reveal/Sealed visibility applied (ADR-0098 area 4): any member whose Media
// is inaccessible or in a Sealed/restricted-unrevealed Library under filter is
// dropped, never gapped — the surviving members keep their relative order. This
// is the canonical ordered-membership interface that MUSIC-5 (Collection Station
// seeds) and MUSIC-6 (Playlist/Collection Offline-Pack targets) consume to turn a
// Collection into a visibility-safe ordered Media list. Inaccessible/Sealed
// members must not leak through counts, gaps, ordering, or downstream
// explanations, so callers building seeds/targets/counts must source membership
// here rather than from the raw collection_media rows.
func (s *Store) ResolveCollectionMembers(ctx context.Context, collectionID CollectionID, filter LibraryFilter) ([]CollectionMember, error) {
	if collectionID == "" {
		return nil, ValidationError("collection ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	plane, err := s.collectionPlaneLocked(ctx, collectionID)
	if errors.Is(err, ErrCollectionNotFound) {
		// Unknown, purged and Sealed-plane Collections resolve to no members.
		return []CollectionMember{}, nil
	}
	if err != nil {
		return nil, err
	}
	owner, err := collectionOwner(ctx, plane.reader, collectionID)
	if err != nil {
		return nil, err
	}
	viewable, err := collectionViewable(ctx, plane.reader, Collection{ID: collectionID, OwnerProfileID: owner}, filter)
	if err != nil {
		return nil, err
	}
	if !viewable {
		// A private Collection the viewer neither owns nor was shared
		// answers like an unknown one.
		return []CollectionMember{}, nil
	}
	members, err := collectionMembers(ctx, plane.reader, collectionID)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return members, nil
	}
	ids := make([]MediaID, len(members))
	for i, m := range members {
		ids[i] = m.MediaID
	}
	visible, err := s.visibleMediaBatchSQL(ctx, ids, filter)
	if err != nil {
		return nil, err
	}
	out := make([]CollectionMember, 0, len(members))
	for _, m := range members {
		if _, ok := visible[m.MediaID]; ok {
			out = append(out, m)
		}
	}
	return out, nil
}

// ResolveCollectionsBatch resolves ordered visible membership and visible
// cover Media for a Library's Collections in O(1) queries, avoiding 2N+1
// per-Collection queries when listing Collections.
func (s *Store) ResolveCollectionsBatch(ctx context.Context, libraryID LibraryID, collections []Collection, filter LibraryFilter) (map[CollectionID][]CollectionMember, map[CollectionID]MediaID, error) {
	membersByCol := make(map[CollectionID][]CollectionMember, len(collections))
	coversByCol := make(map[CollectionID]MediaID, len(collections))
	if len(collections) == 0 {
		return membersByCol, coversByCol, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, nil, err
	}
	plane, err := s.catalogPlaneForLibraryLocked(ctx, libraryID)
	if errors.Is(err, ErrEncryptedLibraryDBDisabled) {
		return membersByCol, coversByCol, nil
	}
	if err != nil {
		return nil, nil, err
	}

	var shareCheckIDs []CollectionID
	for _, c := range collections {
		if c.OwnerProfileID != "" && filter.ViewerProfileID != "" && (filter.SharedScreen || c.OwnerProfileID != filter.ViewerProfileID) {
			shareCheckIDs = append(shareCheckIDs, c.ID)
		}
	}
	ambientShared := make(map[CollectionID]bool)
	profileShared := make(map[CollectionID]bool)
	if len(shareCheckIDs) > 0 {
		encodedIDs, err := json.Marshal(shareCheckIDs)
		if err != nil {
			return nil, nil, err
		}
		rows, err := plane.reader.QueryContext(ctx, `
			SELECT collection_id, grantee_kind, grantee_profile_id
			FROM collection_share
			WHERE collection_id IN (SELECT value FROM json_each(?))
		`, string(encodedIDs))
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var colID CollectionID
			var kind string
			var grantee ProfileID
			if err := rows.Scan(&colID, &kind, &grantee); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			if kind == collectionShareAmbient {
				ambientShared[colID] = true
			} else if kind == collectionShareProfile && grantee == filter.ViewerProfileID {
				profileShared[colID] = true
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, nil, err
		}
	}

	viewableCols := make([]Collection, 0, len(collections))
	viewableIDs := make([]CollectionID, 0, len(collections))
	for _, c := range collections {
		viewable := false
		switch {
		case c.OwnerProfileID == "":
			viewable = true
		case filter.ViewerProfileID == "":
			viewable = false
		case !filter.SharedScreen && c.OwnerProfileID == filter.ViewerProfileID:
			viewable = true
		case !filter.SharedScreen:
			viewable = profileShared[c.ID]
		default:
			viewable = ambientShared[c.ID] && (!filter.PersonalScreen || c.OwnerProfileID == filter.ViewerProfileID || profileShared[c.ID])
		}
		if viewable {
			viewableCols = append(viewableCols, c)
			viewableIDs = append(viewableIDs, c.ID)
		}
	}
	if len(viewableIDs) == 0 {
		return membersByCol, coversByCol, nil
	}

	encodedViewable, err := json.Marshal(viewableIDs)
	if err != nil {
		return nil, nil, err
	}
	rows, err := plane.reader.QueryContext(ctx, `
		SELECT collection_id, media_id, sort_order, added_at_ms
		FROM collection_media
		WHERE collection_id IN (SELECT value FROM json_each(?))
		ORDER BY collection_id, sort_order, media_id
	`, string(encodedViewable))
	if err != nil {
		return nil, nil, err
	}
	rawMembers := make(map[CollectionID][]CollectionMember, len(viewableIDs))
	seenMedia := make(map[MediaID]struct{})
	uniqueMedia := make([]MediaID, 0)
	addMedia := func(id MediaID) {
		if id == "" {
			return
		}
		if _, ok := seenMedia[id]; !ok {
			seenMedia[id] = struct{}{}
			uniqueMedia = append(uniqueMedia, id)
		}
	}
	for rows.Next() {
		var m CollectionMember
		var addedAtMS int64
		if err := rows.Scan(&m.CollectionID, &m.MediaID, &m.SortOrder, &addedAtMS); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		m.AddedAt = time.UnixMilli(addedAtMS).UTC()
		rawMembers[m.CollectionID] = append(rawMembers[m.CollectionID], m)
		addMedia(m.MediaID)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, nil, err
	}
	for _, c := range viewableCols {
		addMedia(c.CoverMediaID)
	}
	if len(uniqueMedia) == 0 {
		return membersByCol, coversByCol, nil
	}
	visible, err := s.visibleMediaIDsSQL(ctx, uniqueMedia, filter)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range viewableCols {
		if c.CoverMediaID != "" {
			if _, ok := visible[c.CoverMediaID]; ok {
				coversByCol[c.ID] = c.CoverMediaID
			}
		}
		for _, m := range rawMembers[c.ID] {
			if _, ok := visible[m.MediaID]; ok {
				membersByCol[c.ID] = append(membersByCol[c.ID], m)
			}
		}
	}
	return membersByCol, coversByCol, nil
}

// CollectionMemberMediaIDs returns just the ordered, visibility-filtered MediaIDs
// of a Collection — the seed/pack-target shape built on ResolveCollectionMembers.
func (s *Store) CollectionMemberMediaIDs(ctx context.Context, collectionID CollectionID, filter LibraryFilter) ([]MediaID, error) {
	members, err := s.ResolveCollectionMembers(ctx, collectionID, filter)
	if err != nil {
		return nil, err
	}
	ids := make([]MediaID, len(members))
	for i, m := range members {
		ids[i] = m.MediaID
	}
	return ids, nil
}

func (s *Store) AddCollectionMedia(ctx context.Context, collectionID CollectionID, ids []MediaID, filter LibraryFilter, now time.Time) (Collection, error) {
	if collectionID == "" {
		return Collection{}, ValidationError("collection ID is required")
	}
	ids = compactMediaIDs(ids)
	if len(ids) == 0 {
		return Collection{}, ValidationError("media IDs are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Collection{}, err
	}
	// One transaction for the whole membership change: a mid-loop failure
	// must not leave the collection partially mutated. Membership lives on the
	// Collection's plane, beside the same-Library Media it references.
	plane, catalog, tx, live, release, err := s.beginCollectionWrite(ctx, collectionID, false, filter)
	if err != nil {
		return Collection{}, err
	}
	defer release()
	c, err := s.collectionInPlaneLocked(ctx, plane, collectionID, false)
	if err != nil {
		return Collection{}, err
	}
	visible, err := visibleProfileStateWriteMedia(ctx, s.liveWriteMediaReaders(catalog), ids, filter, live)
	if err != nil {
		return Collection{}, err
	}
	if len(visible) != len(ids) {
		return Collection{}, ValidationError("media not found")
	}
	next, err := nextCollectionMemberSortOrder(ctx, plane.reader, collectionID)
	if err != nil {
		return Collection{}, err
	}
	nowMS := now.UTC().UnixMilli()
	for _, id := range ids {
		if visible[id].LibraryID != c.LibraryID {
			return Collection{}, ValidationError("collection media must be in the same library")
		}
	}
	// Set-based INSERT chunked by ID: one multi-row
	// statement per 500-ID chunk instead of one INSERT per Media, still inside
	// the single transaction above so a mid-chunk failure rolls back cleanly.
	for start := 0; start < len(ids); start += bulkWriteChunkSize {
		chunk := ids[start:min(start+bulkWriteChunkSize, len(ids))]
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)*4)
		for i, id := range chunk {
			placeholders[i] = "(?, ?, ?, ?)"
			args = append(args, collectionID, id, next, nowMS)
			next++
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO collection_media (collection_id, media_id, sort_order, added_at_ms)
			VALUES `+strings.Join(placeholders, ", "),
			args...); err != nil {
			return Collection{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE collection SET updated_at_ms = ? WHERE id = ?`, nowMS, collectionID); err != nil {
		return Collection{}, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return Collection{}, err
	}
	return s.collectionInPlaneLocked(ctx, plane, collectionID, true)
}

func (s *Store) RemoveCollectionMedia(ctx context.Context, collectionID CollectionID, ids []MediaID, filter LibraryFilter, now time.Time) (Collection, error) {
	if collectionID == "" {
		return Collection{}, ValidationError("collection ID is required")
	}
	ids = compactMediaIDs(ids)
	if len(ids) == 0 {
		return Collection{}, ValidationError("media IDs are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Collection{}, err
	}
	// One transaction for the whole membership change: a mid-loop failure
	// must not leave the collection partially mutated.
	plane, _, tx, live, release, err := s.beginCollectionWrite(ctx, collectionID, true, filter)
	if err != nil {
		return Collection{}, err
	}
	defer release()
	// Set-based DELETE chunked by ID: one statement per
	// 500-ID chunk instead of one DELETE per Media, still inside the single
	// transaction above.
	for start := 0; start < len(ids); start += bulkWriteChunkSize {
		chunk := ids[start:min(start+bulkWriteChunkSize, len(ids))]
		placeholders := make([]string, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, collectionID)
		for i, id := range chunk {
			placeholders[i] = "?"
			args = append(args, id)
		}
		//nolint:gosec // G202: the concatenation is only joined "?" placeholders; all values bound via args.
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM collection_media WHERE collection_id = ? AND media_id IN (`+strings.Join(placeholders, ", ")+`)
		`, args...); err != nil {
			return Collection{}, err
		}
	}
	// A removed cover clears: the cover is always a current member.
	if _, err := tx.ExecContext(ctx, `
		UPDATE collection
		SET updated_at_ms = ?,
		    cover_media_id = CASE WHEN cover_media_id IN (
		        SELECT media_id FROM collection_media WHERE collection_id = ?
		    ) THEN cover_media_id ELSE NULL END
		WHERE id = ?
	`, now.UTC().UnixMilli(), collectionID, collectionID); err != nil {
		return Collection{}, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return Collection{}, err
	}
	return s.collectionInPlaneLocked(ctx, plane, collectionID, true)
}

func (s *Store) ReorderCollectionMedia(ctx context.Context, collectionID CollectionID, ids []MediaID, filter LibraryFilter, now time.Time) (Collection, error) {
	if collectionID == "" {
		return Collection{}, ValidationError("collection ID is required")
	}
	ids = compactMediaIDs(ids)
	if len(ids) == 0 {
		return Collection{}, ValidationError("media IDs are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Collection{}, err
	}
	// One transaction for the whole reorder: failing on member N must not
	// leave members 1..N-1 with their new sort order committed.
	plane, _, tx, live, release, err := s.beginCollectionWrite(ctx, collectionID, false, filter)
	if err != nil {
		return Collection{}, err
	}
	defer release()
	// Set-based UPDATE chunked by ID: one CASE-driven
	// statement assigns every id's new sort_order per 500-ID chunk instead of
	// one UPDATE per Media. RowsAffected for the chunk must still equal the
	// chunk size — anything less means some id wasn't an existing member,
	// exactly like the old per-id zero-rows check, just detected per chunk
	// instead of per item; either way the whole transaction rolls back.
	for start := 0; start < len(ids); start += bulkWriteChunkSize {
		chunk := ids[start:min(start+bulkWriteChunkSize, len(ids))]
		caseWhens := make([]string, len(chunk))
		caseArgs := make([]any, 0, len(chunk)*2)
		idPlaceholders := make([]string, len(chunk))
		idArgs := make([]any, 0, len(chunk))
		for i, id := range chunk {
			caseWhens[i] = "WHEN ? THEN ?"
			caseArgs = append(caseArgs, id, start+i+1)
			idPlaceholders[i] = "?"
			idArgs = append(idArgs, id)
		}
		args := make([]any, 0, len(caseArgs)+1+len(idArgs))
		args = append(args, caseArgs...)
		args = append(args, collectionID)
		args = append(args, idArgs...)
		result, err := tx.ExecContext(ctx, `
			UPDATE collection_media
			SET sort_order = CASE media_id `+strings.Join(caseWhens, " ")+` END
			WHERE collection_id = ? AND media_id IN (`+strings.Join(idPlaceholders, ", ")+`)
		`, args...)
		if err != nil {
			return Collection{}, err
		}
		if n, _ := result.RowsAffected(); n != int64(len(chunk)) {
			return Collection{}, ValidationError("collection member not found")
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE collection SET updated_at_ms = ? WHERE id = ?`, now.UTC().UnixMilli(), collectionID); err != nil {
		return Collection{}, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return Collection{}, err
	}
	return s.collectionInPlaneLocked(ctx, plane, collectionID, true)
}

// collectionPlaneLocked finds the catalog plane that stores a static
// Collection: catalog.db for a plaintext Library, or the protected DB of an
// unsealed Encrypted Library (CORE-0768, ADR-0045). A Collection whose
// Encrypted Library is Sealed is not found, the same answer as an unknown ID.
func (s *Store) collectionPlaneLocked(ctx context.Context, id CollectionID) (catalogPlane, error) {
	var libraryID LibraryID
	err := s.catalogR.QueryRowContext(ctx, `SELECT library_id FROM collection WHERE id = ?`, id).Scan(&libraryID)
	if err == nil {
		return catalogPlane{libraryID: libraryID, writer: s.catalogW, reader: s.catalogR}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return catalogPlane{}, err
	}
	for _, db := range s.encryptedDBs {
		if db == nil || db.state != "unsealed-registered" || db.reader == nil || db.writer == nil {
			continue
		}
		err = db.reader.QueryRowContext(ctx, `SELECT library_id FROM collection WHERE id = ?`, id).Scan(&libraryID)
		if err == nil {
			return catalogPlane{libraryID: libraryID, encrypted: true, writer: db.writer, reader: db.reader}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return catalogPlane{}, err
		}
	}
	return catalogPlane{}, ErrCollectionNotFound
}

func (s *Store) collectionByIDLocked(ctx context.Context, id CollectionID, includeTrash bool) (Collection, error) {
	plane, err := s.collectionPlaneLocked(ctx, id)
	if err != nil {
		return Collection{}, err
	}
	return s.collectionInPlaneLocked(ctx, plane, id, includeTrash)
}

func (s *Store) collectionInPlaneLocked(ctx context.Context, plane catalogPlane, id CollectionID, includeTrash bool) (Collection, error) {
	query := `
		SELECT c.id, c.library_id, c.parent_id, c.name, c.sort_order, c.trashed_at_ms,
		       c.created_at_ms, c.updated_at_ms, COUNT(cm.media_id),
		       c.owner_profile_id, c.cover_media_id
		FROM collection c
		LEFT JOIN collection_media cm ON cm.collection_id = c.id
		WHERE c.id = ?`
	if !includeTrash {
		query += ` AND c.trashed_at_ms IS NULL`
	}
	query += ` GROUP BY c.id`
	c, err := scanCollection(plane.reader.QueryRowContext(ctx, query, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Collection{}, ErrCollectionNotFound
	}
	return c, err
}

// collectionVisibleLocked resolves a Collection and its plane, hiding a
// Collection whose Library the filter cannot see and another Profile's private
// Collection, both with the unknown-Collection answer.
func (s *Store) collectionVisibleLocked(ctx context.Context, id CollectionID, includeTrash bool, filter LibraryFilter) (catalogPlane, Collection, error) {
	plane, err := s.collectionPlaneLocked(ctx, id)
	if err != nil {
		return catalogPlane{}, Collection{}, err
	}
	c, err := s.collectionInPlaneLocked(ctx, plane, id, includeTrash)
	if err != nil {
		return catalogPlane{}, Collection{}, err
	}
	viewable, err := collectionViewable(ctx, plane.reader, c, filter)
	if err != nil {
		return catalogPlane{}, Collection{}, err
	}
	if !viewable {
		return catalogPlane{}, Collection{}, ErrCollectionNotFound
	}
	if err := s.libraryVisibleSQL(ctx, c.LibraryID, filter); err != nil {
		return catalogPlane{}, Collection{}, ErrCollectionNotFound
	}
	return plane, c, nil
}

// collectionEditableLocked is collectionVisibleLocked for member edits: a
// private Collection the viewer sees only through a share is read-only.
func (s *Store) collectionEditableLocked(ctx context.Context, id CollectionID, includeTrash bool, filter LibraryFilter) (catalogPlane, Collection, error) {
	plane, c, err := s.collectionVisibleLocked(ctx, id, includeTrash, filter)
	if err != nil {
		return catalogPlane{}, Collection{}, err
	}
	if c.Private() && (filter.SharedScreen || c.OwnerProfileID != filter.ViewerProfileID) {
		return catalogPlane{}, Collection{}, ErrCollectionReadOnly
	}
	return plane, c, nil
}

// beginCollectionWrite reserves the catalog writer and the Collection's plane
// writer, then admits the Collection only while the request and the live
// policy both may edit it (collectionEditableLocked). release frees both
// writers.
func (s *Store) beginCollectionWrite(ctx context.Context, id CollectionID, includeTrash bool, filter LibraryFilter) (plane catalogPlane, catalog, tx *sql.Tx, live LibraryFilter, release func(), err error) {
	plane, err = s.collectionPlaneLocked(ctx, id)
	if err != nil {
		return catalogPlane{}, nil, nil, LibraryFilter{}, nil, err
	}
	catalog, tx, release, err = s.beginCatalogPlaneWrite(ctx, plane)
	if err != nil {
		return catalogPlane{}, nil, nil, LibraryFilter{}, nil, err
	}
	live, err = s.liveLibraryWriteFilter(ctx, catalog, filter)
	if err == nil {
		err = checkLibraryWritePolicies(filter, profileStateWriteFilter(filter, live), func(policy LibraryFilter) error {
			_, _, err := s.collectionEditableLocked(ctx, id, includeTrash, policy)
			return err
		})
	}
	if err != nil {
		release()
		return catalogPlane{}, nil, nil, LibraryFilter{}, nil, err
	}
	return plane, catalog, tx, live, release, nil
}

// VisibleCollection returns a Collection only when the filter may see it: its
// Library is visible and, if private, the viewer owns it or was shared it. Anything else is
// ErrCollectionNotFound, the same answer as an unknown id.
func (s *Store) VisibleCollection(ctx context.Context, id CollectionID, includeTrash bool, filter LibraryFilter) (Collection, error) {
	if id == "" {
		return Collection{}, ValidationError("id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Collection{}, err
	}
	_, c, err := s.collectionVisibleLocked(ctx, id, includeTrash, filter)
	return c, err
}

// VisibleCollectionCover returns the Collection's cover when the viewer can
// see that member Media, else empty: a cover never reveals hidden Media.
func (s *Store) VisibleCollectionCover(ctx context.Context, c Collection, filter LibraryFilter) (MediaID, error) {
	if c.CoverMediaID == "" {
		return "", nil
	}
	viewable, err := s.collectionViewableNow(ctx, c, filter)
	if err != nil || !viewable {
		return "", err
	}
	visible, err := s.visibleMediaBatchSQL(ctx, []MediaID{c.CoverMediaID}, filter)
	if err != nil {
		return "", err
	}
	if _, ok := visible[c.CoverMediaID]; !ok {
		return "", nil
	}
	return c.CoverMediaID, nil
}

func collectionOwner(ctx context.Context, reader rowsQueryer, id CollectionID) (ProfileID, error) {
	rows, err := reader.QueryContext(ctx, `SELECT owner_profile_id FROM collection WHERE id = ?`, id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var owner sql.NullString
	if rows.Next() {
		if err := rows.Scan(&owner); err != nil {
			return "", err
		}
	}
	return ProfileID(owner.String), rows.Err()
}

func collectionHasMember(ctx context.Context, reader *sql.DB, id CollectionID, mediaID MediaID) (bool, error) {
	var one int
	err := reader.QueryRowContext(ctx, `
		SELECT 1 FROM collection_media WHERE collection_id = ? AND media_id = ?
	`, id, mediaID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func collectionMembers(ctx context.Context, reader rowsQueryer, collectionID CollectionID) ([]CollectionMember, error) {
	rows, err := reader.QueryContext(ctx, `
		SELECT collection_id, media_id, sort_order, added_at_ms
		FROM collection_media
		WHERE collection_id = ?
		ORDER BY sort_order, media_id
	`, collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CollectionMember
	for rows.Next() {
		var m CollectionMember
		var addedAtMS int64
		if err := rows.Scan(&m.CollectionID, &m.MediaID, &m.SortOrder, &addedAtMS); err != nil {
			return nil, err
		}
		m.AddedAt = time.UnixMilli(addedAtMS).UTC()
		out = append(out, m)
	}
	if out == nil {
		out = []CollectionMember{}
	}
	return out, rows.Err()
}

func nextCollectionSortOrder(ctx context.Context, reader *sql.DB, libraryID LibraryID, parentID CollectionID) (int, error) {
	var max sql.NullInt64
	var err error
	if parentID == "" {
		err = reader.QueryRowContext(ctx, `
			SELECT MAX(sort_order) FROM collection
			WHERE library_id = ? AND parent_id IS NULL
		`, libraryID).Scan(&max)
	} else {
		err = reader.QueryRowContext(ctx, `
			SELECT MAX(sort_order) FROM collection
			WHERE library_id = ? AND parent_id = ?
		`, libraryID, parentID).Scan(&max)
	}
	if err != nil {
		return 0, err
	}
	return int(max.Int64) + 1, nil
}

func nextCollectionMemberSortOrder(ctx context.Context, reader *sql.DB, collectionID CollectionID) (int, error) {
	var max sql.NullInt64
	if err := reader.QueryRowContext(ctx, `
		SELECT MAX(sort_order) FROM collection_media WHERE collection_id = ?
	`, collectionID).Scan(&max); err != nil {
		return 0, err
	}
	return int(max.Int64) + 1, nil
}

func collectionDescendant(ctx context.Context, reader *sql.DB, candidate, ancestor CollectionID) (bool, error) {
	var one int
	err := reader.QueryRowContext(ctx, `
		WITH RECURSIVE descendants(id) AS (
			SELECT id FROM collection WHERE parent_id = ?
			UNION ALL
			SELECT c.id FROM collection c JOIN descendants d ON c.parent_id = d.id
		)
		SELECT 1 FROM descendants WHERE id = ? LIMIT 1
	`, ancestor, candidate).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

type collectionScanner interface {
	Scan(dest ...any) error
}

func scanCollection(scanner collectionScanner) (Collection, error) {
	var c Collection
	var parent, owner, cover sql.NullString
	var trashedAt sql.NullInt64
	var createdAtMS, updatedAtMS int64
	if err := scanner.Scan(&c.ID, &c.LibraryID, &parent, &c.Name, &c.SortOrder, &trashedAt, &createdAtMS, &updatedAtMS, &c.MemberCount, &owner, &cover); err != nil {
		return Collection{}, err
	}
	c.OwnerProfileID = ProfileID(owner.String)
	c.CoverMediaID = MediaID(cover.String)
	if parent.Valid {
		c.ParentID = CollectionID(parent.String)
	}
	if trashedAt.Valid {
		t := time.UnixMilli(trashedAt.Int64).UTC()
		c.TrashedAt = &t
	}
	c.CreatedAt = time.UnixMilli(createdAtMS).UTC()
	c.UpdatedAt = time.UnixMilli(updatedAtMS).UTC()
	return c, nil
}

func compactMediaIDs(ids []MediaID) []MediaID {
	out := make([]MediaID, 0, len(ids))
	seen := map[MediaID]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func randomCollectionID() (CollectionID, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return CollectionID("collection-" + hex.EncodeToString(raw[:])), nil
}

// collectionSourceItemsLocked backs the "collection" Source kind (CORE-1684):
// a manual Collection's members in their stored order, value = Collection ID.
// An ordered Collection is the household's playlist, so the order is the
// curator's, never re-sorted. Members the filter hides or that left the
// catalog are dropped before paging, so offset and limit count visible items.
// A trashed, unknown, or hidden-Library Collection yields an empty feed, the
// same answer as an unknown Source value.
func (s *Store) collectionSourceItemsLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	id := CollectionID(strings.TrimSpace(query.Value))
	if id == "" {
		return []SourceItem{}, nil
	}
	plane, _, err := s.collectionVisibleLocked(ctx, id, false, filter)
	if err != nil {
		if errors.Is(err, ErrCollectionNotFound) {
			return []SourceItem{}, nil
		}
		return nil, err
	}
	members, err := collectionMembers(ctx, plane.reader, id)
	if err != nil {
		return nil, err
	}
	ids := make([]MediaID, len(members))
	for i, m := range members {
		ids[i] = m.MediaID
	}
	visible, err := s.visibleMediaBatchSQL(ctx, ids, filter)
	if err != nil {
		return nil, err
	}
	items := []SourceItem{}
	skip := max(offset, 0)
	for _, id := range ids {
		media, ok := visible[id]
		if !ok {
			continue
		}
		if skip > 0 {
			skip--
			continue
		}
		items = append(items, SourceItem{ID: media.ID, Kind: ItemTargetMedia, Title: media.Title, LibraryID: media.LibraryID, Summary: mediaDurationSummary(media.DurationSeconds)})
		if len(items) >= limit {
			break
		}
	}
	return items, nil
}
