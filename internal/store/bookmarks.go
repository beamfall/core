package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"math"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/beamfall/core/internal/serverrole"
)

// Bookmarks (CORE-3671) are a Profile's own marks on Media: a position and an
// optional note. Markers are per-Media and drive chapter and skip logic, so a
// bookmark is its own row in the events DB, keyed by Profile like the other
// engagement tables. Every read and write names the session Profile: another
// Profile's bookmark id behaves exactly like an unknown one. Media outside the
// caller's ceiling is unknown too, so its bookmarks are neither listed nor
// writable.

const (
	// MaxBookmarkNoteBytes caps a bookmark note, in bytes of UTF-8.
	MaxBookmarkNoteBytes = 1024
	// MaxBookmarksPerProfile caps how many bookmarks one Profile keeps.
	MaxBookmarksPerProfile = 2000
	// maxBookmarkPositionSeconds bounds a position well past any real Media.
	maxBookmarkPositionSeconds = 1e8
)

// ErrBookmarkNotFound is returned for an unknown bookmark, another Profile's
// bookmark, and a bookmark whose Media the caller cannot see.
var ErrBookmarkNotFound = errors.New("bookmark not found")

// Bookmark is one of a Profile's bookmarks.
type Bookmark struct {
	ID              string
	ProfileID       ProfileID
	MediaID         MediaID
	PositionSeconds float64
	Note            string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// BookmarkPatch is an update: a nil field keeps the stored value.
type BookmarkPatch struct {
	PositionSeconds *float64
	Note            *string
}

func newBookmarkID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "bookmark-" + hex.EncodeToString(raw[:]), nil
}

func validateBookmarkPosition(position float64) error {
	if math.IsNaN(position) || math.IsInf(position, 0) || position < 0 || position > maxBookmarkPositionSeconds {
		return ValidationError("bookmark position must be a non-negative number of seconds")
	}
	return nil
}

func validateBookmarkNote(note string) error {
	if !utf8.ValidString(note) {
		return ValidationError("bookmark note must be valid UTF-8")
	}
	if len(note) > MaxBookmarkNoteBytes {
		return ValidationError("bookmark note must be at most 1024 bytes")
	}
	return nil
}

const bookmarkColumns = `SELECT id, profile_id, media_id, position_seconds, note, created_at_ms, updated_at_ms FROM bookmark`

func scanBookmark(scan func(...any) error) (Bookmark, error) {
	var bookmark Bookmark
	var createdMS, updatedMS int64
	if err := scan(&bookmark.ID, &bookmark.ProfileID, &bookmark.MediaID, &bookmark.PositionSeconds,
		&bookmark.Note, &createdMS, &updatedMS); err != nil {
		return Bookmark{}, err
	}
	bookmark.CreatedAt = millisToTime(createdMS)
	bookmark.UpdatedAt = millisToTime(updatedMS)
	return bookmark, nil
}

// Bookmarks lists profileID's bookmarks whose Media the filter shows. With a
// mediaID it lists that Media's bookmarks by position; without one it lists
// every bookmark newest first. total counts the visible bookmarks before
// paging. A mediaID the filter hides lists nothing.
func (s *Store) Bookmarks(ctx context.Context, profileID ProfileID, mediaID MediaID, filter LibraryFilter, limit, offset int) ([]Bookmark, int, error) {
	if profileID == "" {
		return nil, 0, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, 0, err
	}
	var rows *sql.Rows
	var err error
	if mediaID != "" {
		rows, err = s.eventsR.QueryContext(ctx, bookmarkColumns+`
			WHERE profile_id = ? AND media_id = ?
			ORDER BY position_seconds, created_at_ms, id`, profileID, mediaID)
	} else {
		rows, err = s.eventsR.QueryContext(ctx, bookmarkColumns+`
			WHERE profile_id = ?
			ORDER BY created_at_ms DESC, id`, profileID)
	}
	if err != nil {
		return nil, 0, err
	}
	all := []Bookmark{}
	for rows.Next() {
		bookmark, err := scanBookmark(rows.Scan)
		if err != nil {
			_ = rows.Close()
			return nil, 0, err
		}
		all = append(all, bookmark)
	}
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// The per-Profile cap bounds this set, so the ceiling is applied in one
	// batch and paging happens after it, keeping total honest.
	ids := make([]MediaID, 0, len(all))
	for _, bookmark := range all {
		ids = append(ids, bookmark.MediaID)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	visible, err := s.visibleMediaIDsSQL(ctx, ids, filter)
	if err != nil {
		return nil, 0, err
	}
	shown := all[:0]
	for _, bookmark := range all {
		if _, ok := visible[bookmark.MediaID]; ok {
			shown = append(shown, bookmark)
		}
	}
	total := len(shown)
	offset = max(0, offset)
	if offset >= total {
		return []Bookmark{}, total, nil
	}
	end := total
	if limit > 0 && offset+limit < total {
		end = offset + limit
	}
	return slices.Clone(shown[offset:end]), total, nil
}

// CreateBookmark adds a bookmark on a Media the filter shows. A Profile at
// MaxBookmarksPerProfile is refused.
func (s *Store) CreateBookmark(ctx context.Context, profileID ProfileID, mediaID MediaID, positionSeconds float64, note string, filter LibraryFilter, now time.Time) (Bookmark, error) {
	if err := s.guardAuthority(serverrole.FaceEngagement); err != nil {
		return Bookmark{}, err
	}
	if profileID == "" {
		return Bookmark{}, ValidationError("profile ID is required")
	}
	if mediaID == "" {
		return Bookmark{}, ValidationError("media ID is required")
	}
	if err := validateBookmarkPosition(positionSeconds); err != nil {
		return Bookmark{}, err
	}
	if err := validateBookmarkNote(note); err != nil {
		return Bookmark{}, err
	}
	id, err := newBookmarkID()
	if err != nil {
		return Bookmark{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Bookmark{}, err
	}
	if err := s.ensureNotPlayerProfileLocked(ctx, profileID); err != nil {
		return Bookmark{}, err
	}
	if _, err := s.visibleMediaSQL(ctx, mediaID, filter); err != nil {
		return Bookmark{}, err
	}
	nowMS := timeToMillis(now.UTC())
	// The count and the insert are one statement, so concurrent creates
	// cannot pass the cap together.
	result, err := s.eventsW.ExecContext(ctx, `
		INSERT INTO bookmark(id, profile_id, media_id, position_seconds, note, created_at_ms, updated_at_ms)
		SELECT ?, ?, ?, ?, ?, ?, ?
		WHERE (SELECT COUNT(*) FROM bookmark WHERE profile_id = ?) < ?
	`, id, profileID, mediaID, positionSeconds, note, nowMS, nowMS, profileID, MaxBookmarksPerProfile)
	if err != nil {
		return Bookmark{}, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return Bookmark{}, err
	} else if n == 0 {
		return Bookmark{}, ValidationError("too many bookmarks for this profile (limit 2000)")
	}
	return Bookmark{
		ID: id, ProfileID: profileID, MediaID: mediaID, PositionSeconds: positionSeconds, Note: note,
		CreatedAt: millisToTime(nowMS), UpdatedAt: millisToTime(nowMS),
	}, nil
}

// ownBookmarkLocked reads profileID's bookmark id when its Media is visible.
func (s *Store) ownBookmarkLocked(ctx context.Context, profileID ProfileID, id string, filter LibraryFilter) (Bookmark, error) {
	bookmark, err := scanBookmark(s.eventsR.QueryRowContext(ctx, bookmarkColumns+`
		WHERE id = ? AND profile_id = ?`, id, profileID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Bookmark{}, ErrBookmarkNotFound
	}
	if err != nil {
		return Bookmark{}, err
	}
	if _, err := s.visibleMediaSQL(ctx, bookmark.MediaID, filter); err != nil {
		var invalid ValidationError
		if errors.As(err, &invalid) {
			return Bookmark{}, ErrBookmarkNotFound
		}
		return Bookmark{}, err
	}
	return bookmark, nil
}

// UpdateBookmark changes the note or position of profileID's bookmark id.
func (s *Store) UpdateBookmark(ctx context.Context, profileID ProfileID, id string, patch BookmarkPatch, filter LibraryFilter, now time.Time) (Bookmark, error) {
	if err := s.guardAuthority(serverrole.FaceEngagement); err != nil {
		return Bookmark{}, err
	}
	if profileID == "" {
		return Bookmark{}, ValidationError("profile ID is required")
	}
	if patch.PositionSeconds == nil && patch.Note == nil {
		return Bookmark{}, ValidationError("nothing to update")
	}
	if patch.PositionSeconds != nil {
		if err := validateBookmarkPosition(*patch.PositionSeconds); err != nil {
			return Bookmark{}, err
		}
	}
	if patch.Note != nil {
		if err := validateBookmarkNote(*patch.Note); err != nil {
			return Bookmark{}, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return Bookmark{}, err
	}
	bookmark, err := s.ownBookmarkLocked(ctx, profileID, id, filter)
	if err != nil {
		return Bookmark{}, err
	}
	if patch.PositionSeconds != nil {
		bookmark.PositionSeconds = *patch.PositionSeconds
	}
	if patch.Note != nil {
		bookmark.Note = *patch.Note
	}
	nowMS := timeToMillis(now.UTC())
	result, err := s.eventsW.ExecContext(ctx, `
		UPDATE bookmark SET position_seconds = ?, note = ?, updated_at_ms = ?
		WHERE id = ? AND profile_id = ?
	`, bookmark.PositionSeconds, bookmark.Note, nowMS, id, profileID)
	if err != nil {
		return Bookmark{}, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return Bookmark{}, err
	} else if n == 0 {
		return Bookmark{}, ErrBookmarkNotFound
	}
	bookmark.UpdatedAt = millisToTime(nowMS)
	return bookmark, nil
}

// DeleteBookmark removes profileID's bookmark id.
func (s *Store) DeleteBookmark(ctx context.Context, profileID ProfileID, id string, filter LibraryFilter) error {
	if err := s.guardAuthority(serverrole.FaceEngagement); err != nil {
		return err
	}
	if profileID == "" {
		return ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	if _, err := s.ownBookmarkLocked(ctx, profileID, id, filter); err != nil {
		return err
	}
	result, err := s.eventsW.ExecContext(ctx, `DELETE FROM bookmark WHERE id = ? AND profile_id = ?`, id, profileID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrBookmarkNotFound
	}
	return nil
}
