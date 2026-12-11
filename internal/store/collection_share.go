package store

import (
	"context"
	"slices"
	"time"
)

// Grantee kinds of a collection_share row (catalog 0166, CORE-2988).
const (
	collectionShareProfile = "profile"
	collectionShareAmbient = "ambient"
)

// CollectionShares is the full read-share set of a private Collection: the
// household Profiles it is shared with and whether shared (Ambient) screens
// may display it. Shares grant reads only; members stay filtered by each
// viewer's own Library access, Reveal and Sealed state.
type CollectionShares struct {
	ProfileIDs []ProfileID
	Ambient    bool
}

// collectionViewableNow resolves the Collection's plane and applies
// collectionViewable outside any caller lock.
func (s *Store) collectionViewableNow(ctx context.Context, c Collection, filter LibraryFilter) (bool, error) {
	if c.OwnerProfileID == "" {
		return true, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.collectionPlaneLocked(ctx, c.ID)
	if err != nil {
		return false, nil
	}
	return collectionViewable(ctx, plane.reader, c, filter)
}

// CollectionSharesFor returns the share set of a private Collection to its
// owner. Anyone else, a household Collection's reader included, gets the
// edit answer: ErrCollectionNotFound when they cannot see it, else
// ErrCollectionReadOnly. A household Collection has no shares.
func (s *Store) CollectionSharesFor(ctx context.Context, id CollectionID, filter LibraryFilter) (CollectionShares, error) {
	if id == "" {
		return CollectionShares{}, ValidationError("id is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return CollectionShares{}, err
	}
	plane, c, err := s.collectionEditableLocked(ctx, id, true, filter)
	if err != nil {
		return CollectionShares{}, err
	}
	if !c.Private() {
		return CollectionShares{ProfileIDs: []ProfileID{}}, nil
	}
	return collectionShares(ctx, plane.reader, id)
}

// SetCollectionShares replaces the share set of a private Collection the
// filter's viewer owns, in one transaction, and returns the stored set. A
// grant or revoke takes effect on the next read: visibility is evaluated per
// request, never cached. Only a private Collection can be shared, and the
// owner is never its own grantee.
func (s *Store) SetCollectionShares(ctx context.Context, id CollectionID, shares CollectionShares, filter LibraryFilter, now time.Time) (CollectionShares, error) {
	if id == "" {
		return CollectionShares{}, ValidationError("id is required")
	}
	profiles := make([]ProfileID, 0, len(shares.ProfileIDs))
	for _, p := range shares.ProfileIDs {
		if p != "" && !slices.Contains(profiles, p) {
			profiles = append(profiles, p)
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return CollectionShares{}, err
	}
	plane, _, tx, live, release, err := s.beginCollectionWrite(ctx, id, true, filter)
	if err != nil {
		return CollectionShares{}, err
	}
	defer release()
	c, err := s.collectionInPlaneLocked(ctx, plane, id, true)
	if err != nil {
		return CollectionShares{}, err
	}
	if !c.Private() {
		return CollectionShares{}, ValidationError("only a private collection can be shared")
	}
	if slices.Contains(profiles, c.OwnerProfileID) {
		return CollectionShares{}, ValidationError("a collection cannot be shared with its owner")
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_share WHERE collection_id = ?`, id); err != nil {
		return CollectionShares{}, err
	}
	nowMS := now.UTC().UnixMilli()
	insert := `INSERT INTO collection_share (collection_id, grantee_kind, grantee_profile_id, actor_profile_id, created_at_ms) VALUES (?, ?, ?, ?, ?)`
	for _, p := range profiles {
		if _, err := tx.ExecContext(ctx, insert, id, collectionShareProfile, p, filter.ViewerProfileID, nowMS); err != nil {
			return CollectionShares{}, err
		}
	}
	if shares.Ambient {
		if _, err := tx.ExecContext(ctx, insert, id, collectionShareAmbient, "", filter.ViewerProfileID, nowMS); err != nil {
			return CollectionShares{}, err
		}
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return CollectionShares{}, err
	}
	return collectionShares(ctx, plane.reader, id)
}

func collectionShares(ctx context.Context, reader rowsQueryer, id CollectionID) (CollectionShares, error) {
	rows, err := reader.QueryContext(ctx, `
		SELECT grantee_kind, grantee_profile_id FROM collection_share
		WHERE collection_id = ?
		ORDER BY grantee_kind, grantee_profile_id
	`, id)
	if err != nil {
		return CollectionShares{}, err
	}
	defer rows.Close()
	out := CollectionShares{ProfileIDs: []ProfileID{}}
	for rows.Next() {
		var kind, grantee string
		if err := rows.Scan(&kind, &grantee); err != nil {
			return CollectionShares{}, err
		}
		switch kind {
		case collectionShareProfile:
			out.ProfileIDs = append(out.ProfileIDs, ProfileID(grantee))
		case collectionShareAmbient:
			out.Ambient = true
		}
	}
	return out, rows.Err()
}
