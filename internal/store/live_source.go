package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/serverrole"
)

// ErrEncryptedLiveLibrary refuses a live lineup in an Encrypted Library, and
// encrypting a Library that holds Live Sources (ADR-0244 D7): guide data and
// locators would otherwise sit in the shared catalog in plaintext.
var ErrEncryptedLiveLibrary = ValidationError("live lineups are not available in an Encrypted Library")

// ErrLiveSourceNotFound reports a Live Source that does not exist or that the
// caller's Library filter hides.
var ErrLiveSourceNotFound = errors.New("live source not found")

// LiveSource is one stored Live Source of a live Library's lineup. It is a
// file-less Media flagged live; the locator is never part of it, see
// LiveSourceLocator.
type LiveSource struct {
	MediaID    MediaID
	LibraryID  LibraryID
	Key        string
	Number     string
	Title      string
	ArtworkRef string
	MaxTunes   int
	Position   int
}

// ScheduleSlot is one stored guide row for a Live Source. It is not a Media.
type ScheduleSlot struct {
	MediaID    MediaID
	LibraryID  LibraryID
	Start      time.Time
	End        time.Time
	Title      string
	Subtitle   string
	Summary    string
	Tags       []string
	ArtworkRef string
	Rating     string
}

// LiveNowNext is the airing and the following Schedule Slot of one Live Source.
type LiveNowNext struct {
	MediaID MediaID
	Now     *ScheduleSlot
	Next    *ScheduleSlot
}

// LiveLineupResult reports what ReplaceLiveLineup stored.
type LiveLineupResult struct {
	Sources  int
	Created  int
	Trashed  int
	Slots    int
	Schedule livesource.ScheduleStats
}

// liveSourceMediaID derives a Live Source's stable Media ID from its Library
// and key, so every ingest of the same lineup keeps the same Media.
func liveSourceMediaID(libraryID LibraryID, key string) MediaID {
	sum := sha256.Sum256([]byte(string(libraryID) + "\x00" + key))
	return MediaID("media-live-" + hex.EncodeToString(sum[:])[:20])
}

// ReplaceLiveLineup stores one ingest of a live Library: the normalized
// lineup as live, file-less Media and the Schedule Slots inside window. It
// replaces the Library's previous lineup and slots in one transaction, trashes
// Live Sources that left the lineup, and refuses an Encrypted Library. A
// lineup that fails normalization stores nothing.
func (s *Store) ReplaceLiveLineup(ctx context.Context, libraryID LibraryID, sources []livesource.Source, slots []livesource.Slot, window livesource.Window) (LiveLineupResult, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return LiveLineupResult{}, err
	}
	if libraryID == "" {
		return LiveLineupResult{}, ValidationError("library ID is required")
	}
	if err := window.Validate(); err != nil {
		return LiveLineupResult{}, ValidationError(err.Error())
	}
	lineup, err := livesource.NormalizeLineup(sources)
	if err != nil {
		return LiveLineupResult{}, ValidationError(err.Error())
	}
	known := make(map[string]struct{}, len(lineup))
	for _, src := range lineup {
		known[src.Key] = struct{}{}
	}
	schedule, stats, err := livesource.NormalizeSchedule(slots, known, window)
	if err != nil {
		return LiveLineupResult{}, ValidationError(err.Error())
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LiveLineupResult{}, err
	}
	now := s.now().UTC()
	result, created, err := s.replaceLiveLineupTx(ctx, libraryID, lineup, schedule, window, now)
	if err != nil {
		return LiveLineupResult{}, err
	}
	result.Schedule = stats
	for _, id := range created {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventCreated, id, nil, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventCreated, "media", id, "error", eventErr)
		}
	}
	return result, nil
}

func (s *Store) replaceLiveLineupTx(ctx context.Context, libraryID LibraryID, lineup []livesource.Source, schedule []livesource.Slot, window livesource.Window, now time.Time) (LiveLineupResult, []MediaID, error) {
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return LiveLineupResult{}, nil, err
	}
	defer tx.Rollback()
	var encrypted int
	err = tx.QueryRowContext(ctx, "SELECT encrypted FROM library WHERE id = ? AND trashed_at_ms IS NULL", libraryID).Scan(&encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return LiveLineupResult{}, nil, ValidationError("library not found")
	}
	if err != nil {
		return LiveLineupResult{}, nil, err
	}
	if encrypted != 0 {
		return LiveLineupResult{}, nil, ErrEncryptedLiveLibrary
	}

	previous, err := liveSourceIDsTx(ctx, tx, libraryID)
	if err != nil {
		return LiveLineupResult{}, nil, err
	}
	result := LiveLineupResult{Sources: len(lineup)}
	var created []MediaID
	ids := make(map[string]MediaID, len(lineup))
	for position, src := range lineup {
		id := liveSourceMediaID(libraryID, src.Key)
		ids[src.Key] = id
		isNew, err := upsertLiveSourceTx(ctx, tx, libraryID, id, src, position)
		if err != nil {
			return LiveLineupResult{}, nil, err
		}
		if isNew {
			created = append(created, id)
		}
		delete(previous, id)
	}
	nowMillis := now.UnixMilli()
	for id := range previous {
		// Deleting the live_source row drops its locator and, by cascade, its slots.
		if _, err := tx.ExecContext(ctx, "DELETE FROM live_source WHERE media_id = ?", id); err != nil {
			return LiveLineupResult{}, nil, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE media SET trashed_at_ms = ? WHERE id = ? AND trashed_at_ms IS NULL", nowMillis, id); err != nil {
			return LiveLineupResult{}, nil, err
		}
		result.Trashed++
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM schedule_slot WHERE library_id = ?", libraryID); err != nil {
		return LiveLineupResult{}, nil, err
	}
	insert, err := tx.PrepareContext(ctx, `
		INSERT INTO schedule_slot(media_id, library_id, start_ms, end_ms, title, subtitle, summary, tags_json, artwork_ref, rating)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return LiveLineupResult{}, nil, err
	}
	defer insert.Close()
	for _, slot := range schedule {
		tags, err := json.Marshal(nonNilTags(slot.Tags))
		if err != nil {
			return LiveLineupResult{}, nil, err
		}
		if _, err := insert.ExecContext(ctx, ids[slot.SourceKey], libraryID, slot.Start.UnixMilli(), slot.End.UnixMilli(),
			slot.Title, slot.Subtitle, slot.Summary, string(tags), slot.ArtworkRef, slot.Rating); err != nil {
			return LiveLineupResult{}, nil, err
		}
		result.Slots++
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO live_lineup(library_id, window_from_ms, window_to_ms, updated_at_ms) VALUES (?, ?, ?, ?)
		ON CONFLICT(library_id) DO UPDATE SET window_from_ms = excluded.window_from_ms,
			window_to_ms = excluded.window_to_ms, updated_at_ms = excluded.updated_at_ms
	`, libraryID, window.From.UnixMilli(), window.To.UnixMilli(), nowMillis); err != nil {
		return LiveLineupResult{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return LiveLineupResult{}, nil, err
	}
	result.Created = len(created)
	return result, created, nil
}

func liveSourceIDsTx(ctx context.Context, tx *sql.Tx, libraryID LibraryID) (map[MediaID]struct{}, error) {
	rows, err := tx.QueryContext(ctx, "SELECT media_id FROM live_source WHERE library_id = ?", libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make(map[MediaID]struct{})
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = struct{}{}
	}
	return ids, rows.Err()
}

// upsertLiveSourceTx writes one Live Source's Media and live_source rows,
// untrashing a Live Source that returned to the lineup. It reports whether
// the Media row is new.
func upsertLiveSourceTx(ctx context.Context, tx *sql.Tx, libraryID LibraryID, id MediaID, src livesource.Source, position int) (bool, error) {
	title := src.Title
	if title == "" {
		title = src.Number
	}
	if title == "" {
		title = src.Key
	}
	var exists int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM media WHERE id = ?", id).Scan(&exists)
	isNew := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isNew {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, mutated_by, live)
		VALUES (?, ?, ?, 0, '', '', ?, 'scan', 1)
		ON CONFLICT(id) DO UPDATE SET title = excluded.title, trashed_at_ms = NULL, live = 1
	`, id, libraryID, title, MediaClassVideo); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO live_source(media_id, library_id, source_key, locator, display_number, artwork_ref, max_tunes, position)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(media_id) DO UPDATE SET locator = excluded.locator, display_number = excluded.display_number,
			artwork_ref = excluded.artwork_ref, max_tunes = excluded.max_tunes, position = excluded.position
	`, id, libraryID, src.Key, src.Locator, src.Number, src.ArtworkRef, src.MaxTunes, position); err != nil {
		return false, err
	}
	return isNew, nil
}

func nonNilTags(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}

// PruneScheduleSlots deletes Schedule Slots that ended before the rolling
// window at now and reports how many it removed.
func (s *Store) PruneScheduleSlots(ctx context.Context, now time.Time) (int64, error) {
	if err := s.guardAuthority(serverrole.FaceCatalogRow); err != nil {
		return 0, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	cutoff := livesource.RollingWindow(now).From.UnixMilli()
	result, err := s.catalogW.ExecContext(ctx, "DELETE FROM schedule_slot WHERE end_ms <= ?", cutoff)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// LiveSources returns a live Library's untrashed lineup in display order,
// without locators. A Library the filter hides reads as empty, like one that
// does not exist.
func (s *Store) LiveSources(ctx context.Context, filter LibraryFilter, libraryID LibraryID) ([]LiveSource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.liveSourcesLocked(ctx, filter, libraryID)
}

func (s *Store) liveSourcesLocked(ctx context.Context, filter LibraryFilter, libraryID LibraryID) ([]LiveSource, error) {
	if visible, err := s.libraryVisibleLocked(ctx, libraryID, filter); err != nil || !visible {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT ls.media_id, ls.library_id, ls.source_key, ls.display_number, m.title, ls.artwork_ref, ls.max_tunes, ls.position
		FROM live_source ls JOIN media m ON m.id = ls.media_id
		WHERE ls.library_id = ? AND m.trashed_at_ms IS NULL
		ORDER BY ls.position, ls.media_id`, libraryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LiveSource
	for rows.Next() {
		var src LiveSource
		if err := rows.Scan(&src.MediaID, &src.LibraryID, &src.Key, &src.Number, &src.Title, &src.ArtworkRef, &src.MaxTunes, &src.Position); err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// LiveSourceLocator returns the opaque locator a tune hands back to the
// owning plugin. It is a server-internal read and never a graph field.
func (s *Store) LiveSourceLocator(ctx context.Context, filter LibraryFilter, mediaID MediaID) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return "", err
	}
	var libraryID LibraryID
	var locator string
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT ls.library_id, ls.locator FROM live_source ls JOIN media m ON m.id = ls.media_id
		WHERE ls.media_id = ? AND m.trashed_at_ms IS NULL`, mediaID).Scan(&libraryID, &locator)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrLiveSourceNotFound
	}
	if err != nil {
		return "", err
	}
	visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
	if err != nil {
		return "", err
	}
	if !visible {
		return "", ErrLiveSourceNotFound
	}
	return locator, nil
}

// ScheduleSlots returns a live Library's Schedule Slots that overlap
// [from, to), ordered by start and then Live Source. The span may be at most
// livesource.MaxWindow. A Library the filter hides reads as empty.
func (s *Store) ScheduleSlots(ctx context.Context, filter LibraryFilter, libraryID LibraryID, from, to time.Time) ([]ScheduleSlot, error) {
	if err := (livesource.Window{From: from, To: to}).Validate(); err != nil {
		return nil, ValidationError(err.Error())
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if visible, err := s.libraryVisibleLocked(ctx, libraryID, filter); err != nil || !visible {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT `+scheduleSlotColumns+` FROM schedule_slot
		WHERE library_id = ? AND end_ms > ? AND start_ms < ?
		ORDER BY start_ms, media_id`, libraryID, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ScheduleSlot
	for rows.Next() {
		slot, err := scanScheduleSlot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, slot)
	}
	return out, rows.Err()
}

// LiveNowNext returns, for each Live Source in a live Library's lineup, the
// slot airing at at and the slot after it, in lineup order. A Library the
// filter hides reads as empty.
func (s *Store) LiveNowNext(ctx context.Context, filter LibraryFilter, libraryID LibraryID, at time.Time) ([]LiveNowNext, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	sources, err := s.liveSourcesLocked(ctx, filter, libraryID)
	if err != nil || len(sources) == 0 {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT `+scheduleSlotColumns+` FROM (
			SELECT *, ROW_NUMBER() OVER (PARTITION BY media_id ORDER BY start_ms) AS rn
			FROM schedule_slot WHERE library_id = ? AND end_ms > ?
		) WHERE rn <= 2 ORDER BY media_id, start_ms`, libraryID, at.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	upcoming := make(map[MediaID][]ScheduleSlot, len(sources))
	for rows.Next() {
		slot, err := scanScheduleSlot(rows)
		if err != nil {
			return nil, err
		}
		upcoming[slot.MediaID] = append(upcoming[slot.MediaID], slot)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]LiveNowNext, 0, len(sources))
	for _, src := range sources {
		entry := LiveNowNext{MediaID: src.MediaID}
		slots := upcoming[src.MediaID]
		if len(slots) > 0 && !slots[0].Start.After(at) {
			entry.Now = &slots[0]
			slots = slots[1:]
		}
		if len(slots) > 0 {
			entry.Next = &slots[0]
		}
		out = append(out, entry)
	}
	return out, nil
}

const scheduleSlotColumns = `media_id, library_id, start_ms, end_ms, title, subtitle, summary, tags_json, artwork_ref, rating`

func scanScheduleSlot(rows *sql.Rows) (ScheduleSlot, error) {
	var slot ScheduleSlot
	var startMillis, endMillis int64
	var tags string
	if err := rows.Scan(&slot.MediaID, &slot.LibraryID, &startMillis, &endMillis, &slot.Title, &slot.Subtitle, &slot.Summary, &tags, &slot.ArtworkRef, &slot.Rating); err != nil {
		return ScheduleSlot{}, err
	}
	slot.Start = time.UnixMilli(startMillis).UTC()
	slot.End = time.UnixMilli(endMillis).UTC()
	if err := json.Unmarshal([]byte(tags), &slot.Tags); err != nil {
		return ScheduleSlot{}, err
	}
	return slot, nil
}

// liveSourcesExistTx reports whether a Library holds any Live Source.
func liveSourcesExistTx(ctx context.Context, tx *sql.Tx, libraryID LibraryID) (bool, error) {
	var one int
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM live_source WHERE library_id = ? LIMIT 1", libraryID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
