package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
)

// mediaVisibilitySQL renders every per-Media visibility rule a read through
// filter applies to a query that aliases media as m: the certification
// ceiling and the Hidden rule (CORE-3804). Every Media read path composes it,
// so no list, search, count, artwork or byte route can return a Media the
// filter must not see.
func mediaVisibilitySQL(filter LibraryFilter) (string, []any) {
	clause, args := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	hidden, hiddenArgs := hiddenMediaClause(filter)
	return clause + hidden, append(args, hiddenArgs...)
}

// planeMediaVisibilitySQL is mediaVisibilitySQL for a query already scoped to
// one Library whose catalog row binds pluginID. The Hidden rule applies even
// when the Library has no certification scale.
func planeMediaVisibilitySQL(pluginID string, filter LibraryFilter) (string, []any) {
	clause, args := planeCertificationFilterSQL(pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	hidden, hiddenArgs := hiddenMediaClause(filter)
	return clause + hidden, append(args, hiddenArgs...)
}

// hiddenMediaClause renders the Hidden rule. A Hidden Media is visible only to
// a session of its owner Profile that has Revealed, and to server-internal
// full scans (AllLibraries, Revealed, no viewer) that scan, identify and
// derive artwork for it. Every other reader, including the ops-class token
// and plugin grants, never sees one.
func hiddenMediaClause(filter LibraryFilter) (string, []any) {
	if filter.Revealed && filter.ViewerProfileID == "" && filter.AllLibraries {
		return "", nil
	}
	if filter.Revealed && filter.ViewerProfileID != "" {
		return `
		  AND NOT EXISTS (SELECT 1 FROM media_hidden mh WHERE mh.media_id = m.id AND mh.profile_id <> ?)`, []any{string(filter.ViewerProfileID)}
	}
	return `
		  AND NOT EXISTS (SELECT 1 FROM media_hidden mh WHERE mh.media_id = m.id)`, nil
}

// SetMediaHidden hides or unhides one Media for profileID (CORE-3804). Hiding
// needs the Media visible through filter, whose viewer must be profileID;
// unhiding needs a Revealed session of the owner, since nobody else can see a
// Hidden Media. An absent, invisible or another Profile's Hidden Media all
// answer "media not found".
func (s *Store) SetMediaHidden(ctx context.Context, profileID ProfileID, mediaID MediaID, hidden bool, filter LibraryFilter) error {
	if profileID == "" || mediaID == "" {
		return ValidationError("profile ID and media ID are required")
	}
	if filter.ViewerProfileID != profileID {
		return ValidationError("media not found")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if err := s.ensureNotPlayerProfileLocked(ctx, profileID); err != nil {
		return err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if err != nil {
		return err
	}
	if _, err := s.visibleMediaSQLFrom(ctx, plane.reader, mediaID, filter); err != nil {
		return err
	}
	if hidden {
		// DO NOTHING keeps the first owner: a Media already Hidden by this
		// Profile stays hidden at its original time.
		_, err = plane.writer.ExecContext(ctx, `
			INSERT INTO media_hidden(media_id, profile_id, hidden_at_ms)
			VALUES (?, ?, ?)
			ON CONFLICT(media_id) DO NOTHING
		`, mediaID, profileID, timeToMillis(s.now().UTC()))
		return err
	}
	_, err = plane.writer.ExecContext(ctx, `DELETE FROM media_hidden WHERE media_id = ? AND profile_id = ?`, mediaID, profileID)
	return err
}

// MediaHidden reports whether mediaID is Hidden by the filter's viewer. It
// answers false for a Media the viewer cannot see.
func (s *Store) MediaHidden(ctx context.Context, mediaID MediaID, filter LibraryFilter) (bool, error) {
	if filter.ViewerProfileID == "" || !filter.Revealed {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	plane, err := s.catalogPlaneForMediaLocked(ctx, mediaID)
	if errors.Is(err, errPlaneMediaNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var owner string
	err = plane.reader.QueryRowContext(ctx, `SELECT profile_id FROM media_hidden WHERE media_id = ?`, mediaID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && owner == string(filter.ViewerProfileID), err
}

// hiddenItemsSQL backs the hidden Source: the viewer's Hidden Media, most
// recently hidden first, across the catalog and every open Encrypted Library.
// It is empty unless the viewer's session has Revealed. Callers hold s.mu.
func (s *Store) hiddenItemsSQL(ctx context.Context, filter LibraryFilter, limit, offset int) ([]SourceItem, error) {
	if !filter.Revealed || filter.ViewerProfileID == "" {
		return []SourceItem{}, nil
	}
	type hiddenRow struct {
		id string
		at int64
	}
	var hidden []hiddenRow
	for _, reader := range s.relationReadersLocked() {
		rows, err := reader.QueryContext(ctx, `SELECT media_id, hidden_at_ms FROM media_hidden WHERE profile_id = ?`, filter.ViewerProfileID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var row hiddenRow
			if err := rows.Scan(&row.id, &row.at); err != nil {
				return nil, errors.Join(err, rows.Close())
			}
			hidden = append(hidden, row)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(hidden, func(a, b hiddenRow) int {
		if c := cmp.Compare(b.at, a.at); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})
	rows := make([]profileItemRow, len(hidden))
	for i, row := range hidden {
		rows[i] = profileItemRow{kind: ItemTargetMedia, id: row.id}
	}
	items, err := s.visibleProfileItemsSQL(ctx, rows, filter)
	if err != nil {
		return nil, err
	}
	offset = max(offset, 0)
	if offset >= len(items) {
		return []SourceItem{}, nil
	}
	items = items[offset:]
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

// playbackGated is filter with every certification ceiling enforced as at the
// byte gate.
func playbackGated(filter LibraryFilter) LibraryFilter {
	filter.PlaybackGate = true
	return filter
}
