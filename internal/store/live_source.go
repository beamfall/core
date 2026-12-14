package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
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

// ErrLiveSnapshotChanged asks a paged reader to restart when a provider
// refresh committed between its bounded generation and row reads.
var ErrLiveSnapshotChanged = errors.New("live lineup changed during read")

// ErrNotLiveLibrary refuses a live lineup in a Library that already holds
// file-backed Media: a live Library holds only Live Sources.
var ErrNotLiveLibrary = ValidationError("live lineups need a live Library; this Library holds file-backed Media")

// LiveSource is one stored Live Source of a live Library's lineup. It is a
// file-less Media flagged live; the locator is never part of it, see
// LiveSourceLocator. Locked is set when a locked certification ceiling keeps
// it visible but refuses a tune, as on every browse surface.
type LiveSource struct {
	MediaID    MediaID
	LibraryID  LibraryID
	Key        string
	Number     string
	Title      string
	ArtworkRef string
	MaxTunes   int
	Position   int
	Locked     bool
}

// ScheduleSlot is one stored guide row for a Live Source. It is not a Media.
// Withheld is set on a slot whose rating the caller's certification ceiling
// may not see (ADR-0244 D5, ADR-0087): its timing and rating stay so the guide
// keeps its shape, and its title, subtitle, summary, tags and artwork are
// cleared.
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
	Withheld   bool
}

// LiveNowNext is the airing and the following Schedule Slot of one Live Source.
type LiveNowNext struct {
	MediaID MediaID
	Now     *ScheduleSlot
	Next    *ScheduleSlot
}

// LiveSourcePage is one stable keyset page of a live Library's visible
// lineup. Generation changes whenever ReplaceLiveLineup commits, so a graph
// cursor can fail closed instead of mixing two provider snapshots. HasMore is
// derived from one bounded look-ahead row; no total count is exposed.
type LiveSourcePage struct {
	Sources    []LiveSource
	Generation int64
	HasMore    bool
}

// ScheduleSlotPage is one stable keyset page of a visible guide window.
// Generation is shared with LiveSourcePage because lineup and Schedule Slots
// are replaced in the same transaction.
type ScheduleSlotPage struct {
	Slots      []ScheduleSlot
	Generation int64
	HasMore    bool
}

const (
	maxLiveSourcePageLimit = 200
	maxSchedulePageLimit   = 5000 // legacy guide compatibility; new page wire caps at 200
	maxSchedulePageIDs     = 128
)

// LiveLineupResult reports what ReplaceLiveLineup stored. Restored counts Live
// Sources that returned to the lineup after an earlier ingest trashed them for
// leaving it. TrashSkipped counts departed Live Sources left in place because
// trash is disabled.
type LiveLineupResult struct {
	Sources      int
	Created      int
	Restored     int
	Trashed      int
	TrashSkipped int
	Slots        int
	Schedule     livesource.ScheduleStats
}

// liveLineupChanges names the Media one ingest created, restored and trashed,
// for the events and activity written after its commit.
type liveLineupChanges struct {
	created  []MediaID
	restored []MediaID
	trashed  []MediaID
}

// ReplaceLiveLineup stores one ingest of a live Library: the normalized
// lineup as live, file-less Media and the Schedule Slots inside window. It
// replaces the Library's previous lineup and slots in one transaction and
// refuses an Encrypted Library or one that holds file-backed Media. A lineup
// that fails normalization stores nothing.
//
// Live Sources that left the lineup go through the recoverable trash like the
// scan's retire sweep (TrashMediaRetiredByScan): each gets a media.trash
// activity entry with no actor and a media.deleted event, and keeps its
// locator so a restore yields a tunable source; the purge cascade removes the
// rest. A Live Source that returns while still in that trash is restored; one
// someone trashed stays trashed. While trash is disabled the ingest still
// stores the lineup and slots but leaves departed Live Sources in place, and
// returns its result with ErrTrashDisabledConfirmationRequired.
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

	// Key first-use, alias resolution and rotation share this lock. Keeping it
	// through the catalog commit prevents two concurrent first ingests from
	// observing different generations or minting divergent identities.
	s.liveIdentityMu.Lock()
	defer s.liveIdentityMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LiveLineupResult{}, err
	}
	now := s.now().UTC()
	result, changes, err := s.replaceLiveLineupTx(ctx, libraryID, lineup, schedule, window, now)
	if err != nil {
		return LiveLineupResult{}, err
	}
	result.Schedule = stats
	// Emit AFTER the catalog write committed (cross-DB ordering: see
	// appendMediaEventLocked). A restored Media announces itself as created,
	// as RestoreMedia does.
	for _, id := range append(changes.created, changes.restored...) {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventCreated, id, nil, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventCreated, "media", id, "error", eventErr)
		}
	}
	payload := mediaDeletedPayload(libraryID)
	for _, id := range changes.trashed {
		if eventErr := s.appendMediaEventLocked(ctx, MediaEventDeleted, id, payload, now); eventErr != nil {
			slog.Warn("media outbox event append failed", "kind", MediaEventDeleted, "media", id, "error", eventErr)
		}
		if err := appendActivitySQL(ctx, s.eventsW, ActivityEntry{
			OccurredAt: now,
			Action:     ActivityMediaTrash,
			TargetType: "media",
			TargetID:   string(id),
			LibraryID:  libraryID,
		}); err != nil {
			return result, err
		}
	}
	if result.TrashSkipped > 0 {
		s.trashDisabledSweepSkips.Add(1)
		return result, ErrTrashDisabledConfirmationRequired
	}
	return result, nil
}

func (s *Store) replaceLiveLineupTx(ctx context.Context, libraryID LibraryID, lineup []livesource.Source, schedule []livesource.Slot, window livesource.Window, now time.Time) (LiveLineupResult, liveLineupChanges, error) {
	var changes liveLineupChanges
	// Validate the target before provisioning first-use identity material. The
	// write transaction repeats this check below, while this preflight keeps the
	// key-verifier crash recovery off the single writer connection.
	if _, err := liveLibraryTarget(ctx, s.catalogR, libraryID); err != nil {
		return LiveLineupResult{}, changes, err
	}
	material, err := s.liveSourceIdentityMaterial(ctx)
	if err != nil {
		return LiveLineupResult{}, changes, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return LiveLineupResult{}, changes, err
	}
	defer tx.Rollback()
	pluginID, err := liveLibraryTarget(ctx, tx, libraryID)
	if err != nil {
		return LiveLineupResult{}, changes, err
	}

	previous, err := liveSourceIDsTx(ctx, tx, libraryID)
	if err != nil {
		return LiveLineupResult{}, changes, err
	}
	result := LiveLineupResult{Sources: len(lineup)}
	ids := make(map[string]MediaID, len(lineup))
	nowMillis := timeToMillis(now)
	for position, src := range lineup {
		id, err := resolveLiveSourceIdentityTx(ctx, tx, material, libraryID, pluginID, src.Key)
		if err != nil {
			return LiveLineupResult{}, changes, err
		}
		ids[src.Key] = id
		isNew, restored, err := upsertLiveSourceTx(ctx, tx, libraryID, id, src, position)
		if err != nil {
			return LiveLineupResult{}, changes, err
		}
		activeIdentity := liveSourceIdentity(material.active, material.scope, libraryID, pluginID, src.Key)
		if err := insertLiveSourceIdentityAliasTx(ctx, tx, id, material.active.version, activeIdentity); err != nil {
			return LiveLineupResult{}, changes, err
		}
		// A source first seen during a rotation also receives the previous alias,
		// so rollback remains a metadata-only generation swap.
		if material.previous != nil {
			previousIdentity := liveSourceIdentity(*material.previous, material.scope, libraryID, pluginID, src.Key)
			if err := insertLiveSourceIdentityAliasTx(ctx, tx, id, material.previous.version, previousIdentity); err != nil {
				return LiveLineupResult{}, changes, err
			}
		}
		switch {
		case isNew:
			changes.created = append(changes.created, id)
		case restored:
			changes.restored = append(changes.restored, id)
		}
		delete(previous, id)
	}
	departed := make([]MediaID, 0, len(previous))
	for id := range previous {
		departed = append(departed, id)
	}
	slices.Sort(departed)
	for _, id := range departed {
		var trashed bool
		if err := tx.QueryRowContext(ctx, "SELECT trashed_at_ms IS NOT NULL FROM media WHERE id = ?", id).Scan(&trashed); err != nil {
			return LiveLineupResult{}, changes, err
		}
		if trashed {
			continue
		}
		if s.trashDisabled {
			result.TrashSkipped++
			continue
		}
		// The shared recoverable Trash write. The live_source row and its
		// locator stay, so a restore yields a tunable source; the slots go with
		// the Library's slot replacement below.
		moved, err := setMediaTrashedAt(ctx, tx, id, now)
		if err != nil {
			return LiveLineupResult{}, changes, err
		}
		if !moved {
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE live_source SET departed_at_ms = ? WHERE media_id = ?", nowMillis, id); err != nil {
			return LiveLineupResult{}, changes, err
		}
		changes.trashed = append(changes.trashed, id)
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM schedule_slot WHERE library_id = ?", libraryID); err != nil {
		return LiveLineupResult{}, changes, err
	}
	insert, err := tx.PrepareContext(ctx, `
		INSERT INTO schedule_slot(media_id, library_id, start_ms, end_ms, title, subtitle, summary, tags_json, artwork_ref, rating)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return LiveLineupResult{}, changes, err
	}
	defer insert.Close()
	for _, slot := range schedule {
		tags, err := json.Marshal(nonNilTags(slot.Tags))
		if err != nil {
			return LiveLineupResult{}, changes, err
		}
		if _, err := insert.ExecContext(ctx, ids[slot.SourceKey], libraryID, slot.Start.UnixMilli(), slot.End.UnixMilli(),
			slot.Title, slot.Subtitle, slot.Summary, string(tags), slot.ArtworkRef, slot.Rating); err != nil {
			return LiveLineupResult{}, changes, err
		}
		result.Slots++
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO live_lineup(library_id, window_from_ms, window_to_ms, updated_at_ms) VALUES (?, ?, ?, ?)
		ON CONFLICT(library_id) DO UPDATE SET window_from_ms = excluded.window_from_ms,
			window_to_ms = excluded.window_to_ms,
			updated_at_ms = CASE
				WHEN excluded.updated_at_ms > live_lineup.updated_at_ms THEN excluded.updated_at_ms
				ELSE live_lineup.updated_at_ms + 1
			END
	`, libraryID, window.From.UnixMilli(), window.To.UnixMilli(), nowMillis); err != nil {
		return LiveLineupResult{}, changes, err
	}
	if err := tx.Commit(); err != nil {
		return LiveLineupResult{}, changes, err
	}
	result.Created = len(changes.created)
	result.Restored = len(changes.restored)
	result.Trashed = len(changes.trashed)
	return result, changes, nil
}

// liveLibraryTarget refuses an ingest into a Library that is missing or
// trashed, Encrypted (ADR-0244 D7), or holding file-backed Media. Core has no
// Library kind for live, so a Library with any Media that is not live is the
// one case the store can tell is not a live Library.
type liveLibraryQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func liveLibraryTarget(ctx context.Context, queryer liveLibraryQuerier, libraryID LibraryID) (string, error) {
	var encrypted int
	var pluginID sql.NullString
	err := queryer.QueryRowContext(ctx,
		"SELECT encrypted, plugin_id FROM library WHERE id = ? AND trashed_at_ms IS NULL", libraryID).Scan(&encrypted, &pluginID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ValidationError("library not found")
	}
	if err != nil {
		return "", err
	}
	if encrypted != 0 {
		return "", ErrEncryptedLiveLibrary
	}
	var fileBacked bool
	if err := queryer.QueryRowContext(ctx,
		"SELECT EXISTS (SELECT 1 FROM media WHERE library_id = ? AND live = 0)", libraryID).Scan(&fileBacked); err != nil {
		return "", err
	}
	if fileBacked {
		return "", ErrNotLiveLibrary
	}
	if !pluginID.Valid || pluginID.String == "" {
		return "", ValidationError("live Library must be bound to a plugin provider")
	}
	return pluginID.String, nil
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

// upsertLiveSourceTx writes one Live Source's Media and live_source rows. It
// reports whether the Media row is new and whether this call restored it from
// the trash an earlier ingest put it in for leaving the lineup. A Live Source
// trashed any other way stays trashed.
func upsertLiveSourceTx(ctx context.Context, tx *sql.Tx, libraryID LibraryID, id MediaID, src livesource.Source, position int) (isNew, restored bool, err error) {
	title := src.Title
	if title == "" {
		title = src.Number
	}
	if title == "" {
		title = src.Key
	}
	var exists int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM media WHERE id = ?", id).Scan(&exists)
	isNew = errors.Is(err, sql.ErrNoRows)
	if err != nil && !isNew {
		return false, false, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO media(id, library_id, title, duration_seconds, container, codec, media_class, mutated_by, live)
		VALUES (?, ?, ?, 0, '', '', ?, 'scan', 1)
		ON CONFLICT(id) DO UPDATE SET title = excluded.title, live = 1
	`, id, libraryID, title, MediaClassVideo); err != nil {
		return false, false, err
	}
	if !isNew {
		result, err := tx.ExecContext(ctx, `
			UPDATE media SET trashed_at_ms = NULL
			WHERE id = ? AND trashed_at_ms IS NOT NULL
			  AND trashed_at_ms = (SELECT departed_at_ms FROM live_source WHERE media_id = ?)
		`, id, id)
		if err != nil {
			return false, false, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return false, false, err
		}
		restored = affected != 0
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO live_source(media_id, library_id, source_key, locator, display_number, artwork_ref, max_tunes, position)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(media_id) DO UPDATE SET locator = excluded.locator, display_number = excluded.display_number,
			artwork_ref = excluded.artwork_ref, max_tunes = excluded.max_tunes, position = excluded.position,
			departed_at_ms = NULL
	`, id, libraryID, src.Key, src.Locator, src.Number, src.ArtworkRef, src.MaxTunes, position); err != nil {
		return false, false, err
	}
	return isNew, restored, nil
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
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// Guide pages share the lineup generation. Advance every affected
	// Library before deleting its old slots so a conditional read cannot
	// mistake a pruned representation for its prior snapshot.
	if _, err := tx.ExecContext(ctx, `
		UPDATE live_lineup SET updated_at_ms = updated_at_ms + 1
		WHERE library_id IN (
			SELECT DISTINCT library_id FROM schedule_slot WHERE end_ms <= ?
		)`, cutoff); err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM schedule_slot WHERE end_ms <= ?", cutoff)
	if err != nil {
		return 0, err
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return removed, nil
}

// LiveSources returns a live Library's untrashed lineup in display order,
// without locators. A Library the filter hides reads as empty, like one that
// does not exist, and the caller's certification ceiling composes as on every
// browse read: a hiding ceiling drops a Live Source, a locked one flags it.
func (s *Store) LiveSources(ctx context.Context, filter LibraryFilter, libraryID LibraryID) ([]LiveSource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.liveSourcesLocked(ctx, filter, libraryID)
}

// LiveLineupGeneration returns the generation of a visible live Library's
// last committed lineup/schedule snapshot. The boolean is false for an
// unknown, hidden, sealed or not-yet-ingested Library, keeping those cases
// indistinguishable at the store boundary.
func (s *Store) LiveLineupGeneration(ctx context.Context, filter LibraryFilter, libraryID LibraryID) (int64, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, false, err
	}
	visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
	if err != nil || !visible {
		return 0, false, err
	}
	var generation int64
	err = s.catalogR.QueryRowContext(ctx, "SELECT updated_at_ms FROM live_lineup WHERE library_id = ?", libraryID).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return generation, true, nil
}

// LiveSourcesPage returns at most limit visible Live Sources after the
// (position, media id) keyset. The database reads only limit+1 rows so a first
// page never materializes the rest of a 5,000-source lineup. The caller must
// round-trip a keyset from a prior page; graph owns its authenticated encoding.
func (s *Store) LiveSourcesPage(ctx context.Context, filter LibraryFilter, libraryID LibraryID, afterPosition int, afterID MediaID, limit int) (LiveSourcePage, error) {
	limit = min(max(limit, 1), maxLiveSourcePageLimit)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LiveSourcePage{}, err
	}
	if visible, err := s.libraryVisibleLocked(ctx, libraryID, filter); err != nil || !visible {
		return LiveSourcePage{}, err
	}
	var page LiveSourcePage
	if err := s.catalogR.QueryRowContext(ctx, "SELECT updated_at_ms FROM live_lineup WHERE library_id = ?", libraryID).Scan(&page.Generation); errors.Is(err, sql.ErrNoRows) {
		return page, nil
	} else if err != nil {
		return LiveSourcePage{}, err
	}
	certJSON, grantedJSON := certificationFilterArgs(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	query := liveSourcesFirstPageQuery
	args := []any{libraryID, certJSON, grantedJSON, limit + 1}
	if afterID != "" {
		query = liveSourcesAfterPageQuery
		args = []any{libraryID, afterPosition, afterPosition, afterID, certJSON, grantedJSON, limit + 1}
	}
	rows, err := s.catalogR.QueryContext(ctx, query, args...)
	if err != nil {
		return LiveSourcePage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return LiveSourcePage{}, err
		}
		var src LiveSource
		if err := rows.Scan(&src.MediaID, &src.LibraryID, &src.Key, &src.Number, &src.Title, &src.ArtworkRef, &src.MaxTunes, &src.Position); err != nil {
			return LiveSourcePage{}, err
		}
		page.Sources = append(page.Sources, src)
	}
	if err := rows.Err(); err != nil {
		return LiveSourcePage{}, err
	}
	if len(page.Sources) > limit {
		page.HasMore = true
		page.Sources = page.Sources[:limit]
	}
	if filter.PlaybackGate || len(page.Sources) == 0 {
		return page, s.ensureLiveGenerationLocked(ctx, libraryID, page.Generation)
	}
	items := make([]SourceItem, len(page.Sources))
	for i, src := range page.Sources {
		items[i] = SourceItem{ID: src.MediaID, Kind: "media"}
	}
	if err := s.annotateLockedLocked(ctx, filter.Certification, items, filter.GrantedMediaIDs); err != nil {
		return LiveSourcePage{}, err
	}
	for i := range page.Sources {
		page.Sources[i].Locked = items[i].Locked
	}
	return page, s.ensureLiveGenerationLocked(ctx, libraryID, page.Generation)
}

func (s *Store) liveSourcesLocked(ctx context.Context, filter LibraryFilter, libraryID LibraryID) ([]LiveSource, error) {
	if visible, err := s.libraryVisibleLocked(ctx, libraryID, filter); err != nil || !visible {
		return nil, err
	}
	certJSON, grantedJSON := certificationFilterArgs(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	rows, err := s.catalogR.QueryContext(ctx, liveSourcesAllQuery, libraryID, certJSON, grantedJSON)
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if filter.PlaybackGate || len(out) == 0 {
		return out, nil
	}
	items := make([]SourceItem, len(out))
	for i, src := range out {
		items[i] = SourceItem{ID: src.MediaID, Kind: "media"}
	}
	if err := s.annotateLockedLocked(ctx, filter.Certification, items, filter.GrantedMediaIDs); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Locked = items[i].Locked
	}
	return out, nil
}

// LiveSourceLocator returns the opaque locator a tune hands back to the
// owning plugin. It is a server-internal read and never a graph field. A tune
// is a playback, so the caller's certification ceiling applies as at the byte
// gate whatever filter.PlaybackGate says: a locked Live Source is refused.
func (s *Store) LiveSourceLocator(ctx context.Context, filter LibraryFilter, mediaID MediaID) (string, error) {
	tuning, err := s.LiveSourceTuning(ctx, filter, mediaID)
	if err != nil {
		return "", err
	}
	return tuning.Locator, nil
}

// LiveTuning is what a tune needs to know about one Live Source: its Library,
// its opaque locator and the provider's limit on concurrent tunes across that
// Library (0 means no limit). It carries no origin URL; the plugin resolves
// the locator to one at tune time (ADR-0244 D4).
type LiveTuning struct {
	MediaID   MediaID
	LibraryID LibraryID
	Locator   string
	MaxTunes  int
}

// LiveSourceTuning reads a Live Source's tuning facts under the caller's
// library visibility and certification ceiling, exactly like
// LiveSourceLocator. A hidden, trashed or unknown Live Source reads as
// ErrLiveSourceNotFound.
func (s *Store) LiveSourceTuning(ctx context.Context, filter LibraryFilter, mediaID MediaID) (LiveTuning, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return LiveTuning{}, err
	}
	return s.liveTuningLocked(ctx, filter, mediaID)
}

// liveTuningLocked is LiveSourceTuning for a caller that holds s.mu.
func (s *Store) liveTuningLocked(ctx context.Context, filter LibraryFilter, mediaID MediaID) (LiveTuning, error) {
	certJSON, grantedJSON := certificationFilterArgs(filter.Certification, true, filter.GrantedMediaIDs)
	tuning := LiveTuning{MediaID: mediaID}
	err := s.catalogR.QueryRowContext(ctx, liveTuningQuery, mediaID, certJSON, grantedJSON).Scan(&tuning.LibraryID, &tuning.Locator, &tuning.MaxTunes)
	if errors.Is(err, sql.ErrNoRows) {
		return LiveTuning{}, ErrLiveSourceNotFound
	}
	if err != nil {
		return LiveTuning{}, err
	}
	visible, err := s.libraryVisibleLocked(ctx, tuning.LibraryID, filter)
	if err != nil {
		return LiveTuning{}, err
	}
	if !visible {
		return LiveTuning{}, ErrLiveSourceNotFound
	}
	return tuning, nil
}

// ScheduleSlots returns a live Library's Schedule Slots that overlap
// [from, to), ordered by start and then Live Source. The span may be at most
// livesource.MaxWindow. A Library the filter hides reads as empty, and slots
// of a trashed Live Source or one the caller's certification ceiling hides
// are left out.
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
	certJSON, grantedJSON := certificationFilterArgs(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	rows, err := s.catalogR.QueryContext(ctx, scheduleSlotsQuery, libraryID, from.UnixMilli(), to.UnixMilli(), certJSON, grantedJSON)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	withhold, err := s.slotWithholderLocked(ctx, filter, libraryID)
	if err != nil {
		return nil, err
	}
	var out []ScheduleSlot
	for rows.Next() {
		slot, err := scanScheduleSlot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, withhold(slot))
	}
	return out, rows.Err()
}

// ScheduleSlotsPage returns one bounded visible-window guide page ordered by
// (start, Live Source Media id). only is an optional bounded set of rows a
// virtualized guide currently displays; it is folded into this one SQL read,
// avoiding an N+1 query or provider refresh per source.
func (s *Store) ScheduleSlotsPage(ctx context.Context, filter LibraryFilter, libraryID LibraryID, from, to time.Time, only []MediaID, afterStart time.Time, afterID MediaID, limit int) (ScheduleSlotPage, error) {
	if err := (livesource.Window{From: from, To: to}).Validate(); err != nil {
		return ScheduleSlotPage{}, ValidationError(err.Error())
	}
	if len(only) > maxSchedulePageIDs {
		return ScheduleSlotPage{}, ValidationError("too many live source IDs")
	}
	limit = min(max(limit, 1), maxSchedulePageLimit)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ScheduleSlotPage{}, err
	}
	if visible, err := s.libraryVisibleLocked(ctx, libraryID, filter); err != nil || !visible {
		return ScheduleSlotPage{}, err
	}
	var page ScheduleSlotPage
	if err := s.catalogR.QueryRowContext(ctx, "SELECT updated_at_ms FROM live_lineup WHERE library_id = ?", libraryID).Scan(&page.Generation); errors.Is(err, sql.ErrNoRows) {
		return page, nil
	} else if err != nil {
		return ScheduleSlotPage{}, err
	}
	if only != nil && len(only) == 0 {
		return page, nil
	}
	onlyJSON := "[]"
	if len(only) > 0 {
		encodedOnly, err := json.Marshal(only)
		if err != nil {
			return ScheduleSlotPage{}, err
		}
		onlyJSON = string(encodedOnly)
	}
	certJSON, grantedJSON := certificationFilterArgs(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	query := scheduleSlotsFirstPageQuery
	args := []any{libraryID, from.UnixMilli(), to.UnixMilli(), len(only), onlyJSON, certJSON, grantedJSON, limit + 1}
	if afterID != "" {
		query = scheduleSlotsAfterPageQuery
		startMillis := afterStart.UnixMilli()
		args = []any{libraryID, from.UnixMilli(), to.UnixMilli(), len(only), onlyJSON, startMillis, startMillis, afterID, certJSON, grantedJSON, limit + 1}
	}
	rows, err := s.catalogR.QueryContext(ctx, query, args...)
	if err != nil {
		return ScheduleSlotPage{}, err
	}
	defer rows.Close()
	withhold, err := s.slotWithholderLocked(ctx, filter, libraryID)
	if err != nil {
		return ScheduleSlotPage{}, err
	}
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return ScheduleSlotPage{}, err
		}
		slot, err := scanScheduleSlot(rows)
		if err != nil {
			return ScheduleSlotPage{}, err
		}
		page.Slots = append(page.Slots, withhold(slot))
	}
	if err := rows.Err(); err != nil {
		return ScheduleSlotPage{}, err
	}
	if len(page.Slots) > limit {
		page.HasMore = true
		page.Slots = page.Slots[:limit]
	}
	return page, s.ensureLiveGenerationLocked(ctx, libraryID, page.Generation)
}

func (s *Store) ensureLiveGenerationLocked(ctx context.Context, libraryID LibraryID, expected int64) error {
	var current int64
	if err := s.catalogR.QueryRowContext(ctx, "SELECT updated_at_ms FROM live_lineup WHERE library_id = ?", libraryID).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLiveSnapshotChanged
		}
		return err
	}
	if current != expected {
		return ErrLiveSnapshotChanged
	}
	return nil
}

// bumpLiveLineupGenerationForMediaTx invalidates page cursors when a Live
// Source is manually trashed or restored outside provider replacement. It is
// a no-op for ordinary file-backed Media.
func bumpLiveLineupGenerationForMediaTx(ctx context.Context, tx *sql.Tx, mediaID MediaID) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE live_lineup SET updated_at_ms = updated_at_ms + 1
		WHERE library_id = (SELECT library_id FROM live_source WHERE media_id = ?)`, mediaID)
	return err
}

// LiveNowNextForSources returns now/next only for the bounded visible source
// page supplied by the caller. It preserves the normal Library and
// certification policy while avoiding the legacy all-lineup now/next scan.
func (s *Store) LiveNowNextForSources(ctx context.Context, filter LibraryFilter, libraryID LibraryID, at time.Time, ids []MediaID) ([]LiveNowNext, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > maxLiveSourcePageLimit {
		return nil, ValidationError("too many live source IDs")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	if visible, err := s.libraryVisibleLocked(ctx, libraryID, filter); err != nil || !visible {
		return nil, err
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	certJSON, grantedJSON := certificationFilterArgs(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	rows, err := s.catalogR.QueryContext(ctx, liveNowNextForSourcesQuery, libraryID, at.UnixMilli(), string(idsJSON), certJSON, grantedJSON)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	withhold, err := s.slotWithholderLocked(ctx, filter, libraryID)
	if err != nil {
		return nil, err
	}
	upcoming := make(map[MediaID][]ScheduleSlot, len(ids))
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		slot, err := scanScheduleSlot(rows)
		if err != nil {
			return nil, err
		}
		upcoming[slot.MediaID] = append(upcoming[slot.MediaID], withhold(slot))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]LiveNowNext, 0, len(ids))
	for _, id := range ids {
		entry := LiveNowNext{MediaID: id}
		slots := upcoming[id]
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

// LiveNowNext returns, for each Live Source in a live Library's lineup, the
// slot airing at at and the slot after it, in lineup order. It covers the Live
// Sources LiveSources returns to the same filter. A Library the filter hides
// reads as empty.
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
		) ss WHERE ss.rn <= 2 ORDER BY ss.media_id, ss.start_ms`, libraryID, at.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	withhold, err := s.slotWithholderLocked(ctx, filter, libraryID)
	if err != nil {
		return nil, err
	}
	upcoming := make(map[MediaID][]ScheduleSlot, len(sources))
	for rows.Next() {
		slot, err := scanScheduleSlot(rows)
		if err != nil {
			return nil, err
		}
		upcoming[slot.MediaID] = append(upcoming[slot.MediaID], withhold(slot))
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

// slotWithholderLocked returns the redaction the caller's certification
// ceiling applies to a live Library's Schedule Slots (ADR-0244 D5). A slot is
// withheld when the ceiling bound to the Library's plugin does not allow its
// rating; an unrated slot is withheld unless the ceiling admits unrated
// content (ADR-0087 §1). A slot of a Live Source the Profile holds an
// AccessGrant for is shown. A locked ceiling withholds too: a guide row has no
// play gate of its own to defer the refusal to.
func (s *Store) slotWithholderLocked(ctx context.Context, filter LibraryFilter, libraryID LibraryID) (func(ScheduleSlot) ScheduleSlot, error) {
	keep := func(slot ScheduleSlot) ScheduleSlot { return slot }
	if len(filter.Certification) == 0 {
		return keep, nil
	}
	var pluginID sql.NullString
	err := s.catalogR.QueryRowContext(ctx, "SELECT plugin_id FROM library WHERE id = ?", libraryID).Scan(&pluginID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !pluginID.Valid {
		return keep, nil
	}
	if err != nil {
		return nil, err
	}
	var ceiling *CertificationConstraint
	for i := range filter.Certification {
		if filter.Certification[i].PluginID == pluginID.String {
			ceiling = &filter.Certification[i]
			break
		}
	}
	if ceiling == nil {
		return keep, nil
	}
	granted := make(map[MediaID]bool, len(filter.GrantedMediaIDs))
	for _, id := range filter.GrantedMediaIDs {
		granted[id] = true
	}
	allowed := make(map[string]bool, len(ceiling.Allowed))
	for _, value := range ceiling.Allowed {
		allowed[value] = true
	}
	allowUnrated := ceiling.AllowUnrated
	return func(slot ScheduleSlot) ScheduleSlot {
		if granted[slot.MediaID] {
			return slot
		}
		if slot.Rating == "" && allowUnrated || slot.Rating != "" && allowed[slot.Rating] {
			return slot
		}
		return ScheduleSlot{
			MediaID:   slot.MediaID,
			LibraryID: slot.LibraryID,
			Start:     slot.Start,
			End:       slot.End,
			Tags:      []string{},
			Rating:    slot.Rating,
			Withheld:  true,
		}
	}, nil
}

const scheduleSlotColumns = `ss.media_id, ss.library_id, ss.start_ms, ss.end_ms, ss.title, ss.subtitle, ss.summary, ss.tags_json, ss.artwork_ref, ss.rating`

const (
	liveSourcesFirstPageQuery = `
		SELECT ls.media_id, ls.library_id, ls.source_key, ls.display_number, m.title, ls.artwork_ref, ls.max_tunes, ls.position
		FROM live_source ls JOIN media m ON m.id = ls.media_id
		WHERE ls.library_id = ? AND m.trashed_at_ms IS NULL` + certificationFilterPredicate + `
		ORDER BY ls.position, ls.media_id LIMIT ?`

	liveSourcesAfterPageQuery = `
		SELECT ls.media_id, ls.library_id, ls.source_key, ls.display_number, m.title, ls.artwork_ref, ls.max_tunes, ls.position
		FROM live_source ls JOIN media m ON m.id = ls.media_id
		WHERE ls.library_id = ? AND m.trashed_at_ms IS NULL
		  AND (ls.position > ? OR (ls.position = ? AND ls.media_id > ?))` + certificationFilterPredicate + `
		ORDER BY ls.position, ls.media_id LIMIT ?`

	liveSourcesAllQuery = `
		SELECT ls.media_id, ls.library_id, ls.source_key, ls.display_number, m.title, ls.artwork_ref, ls.max_tunes, ls.position
		FROM live_source ls JOIN media m ON m.id = ls.media_id
		WHERE ls.library_id = ? AND m.trashed_at_ms IS NULL` + certificationFilterPredicate + `
		ORDER BY ls.position, ls.media_id`

	liveTuningQuery = `
		SELECT ls.library_id, ls.locator, ls.max_tunes FROM live_source ls JOIN media m ON m.id = ls.media_id
		WHERE ls.media_id = ? AND m.trashed_at_ms IS NULL` + certificationFilterPredicate

	scheduleSlotsQuery = `
		SELECT ` + scheduleSlotColumns + ` FROM schedule_slot ss JOIN media m ON m.id = ss.media_id
		WHERE ss.library_id = ? AND ss.end_ms > ? AND ss.start_ms < ? AND m.trashed_at_ms IS NULL` + certificationFilterPredicate + `
		ORDER BY ss.start_ms, ss.media_id`

	scheduleSlotsFirstPageQuery = `
		SELECT ` + scheduleSlotColumns + ` FROM schedule_slot ss JOIN media m ON m.id = ss.media_id
		WHERE ss.library_id = ? AND ss.end_ms > ? AND ss.start_ms < ? AND m.trashed_at_ms IS NULL
		  AND (? = 0 OR ss.media_id IN (SELECT value FROM json_each(?)))` + certificationFilterPredicate + `
		ORDER BY ss.start_ms, ss.media_id LIMIT ?`

	scheduleSlotsAfterPageQuery = `
		SELECT ` + scheduleSlotColumns + ` FROM schedule_slot ss JOIN media m ON m.id = ss.media_id
		WHERE ss.library_id = ? AND ss.end_ms > ? AND ss.start_ms < ? AND m.trashed_at_ms IS NULL
		  AND (? = 0 OR ss.media_id IN (SELECT value FROM json_each(?)))
		  AND (ss.start_ms > ? OR (ss.start_ms = ? AND ss.media_id > ?))` + certificationFilterPredicate + `
		ORDER BY ss.start_ms, ss.media_id LIMIT ?`

	liveNowNextForSourcesQuery = `
		SELECT ` + scheduleSlotColumns + ` FROM (
			SELECT *, ROW_NUMBER() OVER (PARTITION BY media_id ORDER BY start_ms) AS rn
			FROM schedule_slot WHERE library_id = ? AND end_ms > ?
			  AND media_id IN (SELECT value FROM json_each(?))
		) ss JOIN media m ON m.id = ss.media_id
		WHERE ss.rn <= 2 AND m.trashed_at_ms IS NULL` + certificationFilterPredicate + `
		ORDER BY ss.media_id, ss.start_ms`
)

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

// MediaIsLive reports whether a Media row is a Live Source. It reads only the
// shared catalog, where every Live Source lives (an Encrypted Library never
// holds one), and answers false for a Media it does not hold. Callers resolve
// visibility first.
func (s *Store) MediaIsLive(ctx context.Context, id MediaID) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	return s.mediaIsLiveLocked(ctx, id)
}

// mediaIsLiveLocked is MediaIsLive for a caller that holds s.mu.
func (s *Store) mediaIsLiveLocked(ctx context.Context, id MediaID) (bool, error) {
	var live bool
	err := s.catalogR.QueryRowContext(ctx, "SELECT live FROM media WHERE id = ?", id).Scan(&live)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return live, err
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
