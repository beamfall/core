package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

// ProfileHideWatchedPrefKey is the reserved per-Profile preference that hides
// Media the Profile has finished from catalog shelves and from library browse
// that names no watch filter (CORE-2836). It lives in profile_client_prefs so
// every client shares it and it needs no schema change. "on" turns it on, matching the other boolean prefs; any
// other value, or no row, leaves it off.
const ProfileHideWatchedPrefKey = "profile.hide-watched"

// profileHideWatchedLocked reports whether profileID has hide watched on. The
// caller holds s.mu.
func (s *Store) profileHideWatchedLocked(ctx context.Context, profileID ProfileID) (bool, error) {
	if profileID == "" {
		return false, nil
	}
	var value string
	err := s.catalogR.QueryRowContext(ctx, `
		SELECT value FROM profile_client_prefs WHERE profile_id = ? AND key = ?
	`, profileID, ProfileHideWatchedPrefKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return value == "on", err
}

// hideWatchedApplies reports whether a Source kind is a catalog shelf that
// hide watched filters. The Profile's own engagement lists (what it is
// watching, has played, saved or rated) are about its history and keep
// finished Media.
func hideWatchedApplies(kind string) bool {
	switch kind {
	case "continue-watching", "next-up", "recently-played", "most-played", "watchlist",
		"favorites", "rated", "queue", "resume-progress", "top-tracks", "top-artists",
		"top-albums", "listening-summary", "watched-by-any-profile", "calendar":
		return false
	}
	return true
}

// watchedMediaLocked returns the Media profileID has finished. The caller
// holds s.mu.
func (s *Store) watchedMediaLocked(ctx context.Context, profileID ProfileID) (map[MediaID]bool, error) {
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT media_id FROM playback_progress WHERE profile_id = ? AND watched <> 0
	`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	watched := map[MediaID]bool{}
	for rows.Next() {
		var id MediaID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		watched[id] = true
	}
	return watched, rows.Err()
}

// dropWatched removes the finished Media from items. A rolled-up container
// card drops once every Media it stands for is finished; any other Entity
// card passes through, since browse judges its finished state.
func dropWatched(items []SourceItem, watched map[MediaID]bool) []SourceItem {
	out := make([]SourceItem, 0, len(items))
	for _, item := range items {
		if item.Kind != "entity" {
			if watched[item.ID] {
				continue
			}
		} else if members := cardMembers(item); len(members) > 0 && !slices.ContainsFunc(members, func(id MediaID) bool { return !watched[id] }) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// cardMembers returns the Media a rolled-up card stands for after the mute
// pass: the survivors when it ran, else every member.
func cardMembers(item SourceItem) []MediaID {
	if item.visibleMembers != nil {
		return item.visibleMembers
	}
	return item.rollUpMembers
}

// hiddenWatchedLocked returns the finished Media a Hide watched read leaves
// out. An explicit Section progress filter takes precedence over the default
// Hide Watched preference. The caller holds s.mu.
func (s *Store) hiddenWatchedLocked(ctx context.Context, query SourceQuery) (map[MediaID]bool, error) {
	if query.Layout.ProgressFilter != "" || !hideWatchedApplies(query.Kind) {
		return nil, nil
	}
	hide, err := s.profileHideWatchedLocked(ctx, query.ProfileID)
	if err != nil || !hide {
		return nil, err
	}
	watched, err := s.watchedMediaLocked(ctx, query.ProfileID)
	if err != nil || len(watched) == 0 {
		return nil, err
	}
	return watched, nil
}

// profileFilteredChunk is how many raw items a filtered page reads at a time
// (a variable so tests can page across chunks).
var profileFilteredChunk = 500

// profileSourceItemsLocked reads one page of a Source for a Profile.
//
// Per-Profile Mute (ADR-0054) is an implicit negative Source predicate applied
// here, at Source evaluation, so every passive-discovery rail is filtered
// uniformly. It is deliberately NOT applied in SearchMedia or any direct media
// fetch: a muted target stays searchable and playable (§2.2). Hide watched
// (CORE-2836) drops finished Media from catalog shelves the same way. A
// profile-less read or a text search passes through unchanged.
//
// With either filter in play the page is taken from the filtered list: the
// Source is read from the top in chunks, each raw item read and filtered once,
// until offset+limit items survive or the Source runs out, so a See All never
// ends early on a short page. A deep page still costs a scan of everything
// above it. The caller holds s.mu.
func (s *Store) profileSourceItemsLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	visibility, err := s.sourceProfileVisibilityLocked(ctx, query)
	if err != nil {
		return nil, err
	}
	if visibility == nil {
		return s.sourceItemsForKind(ctx, filter, query, limit, offset)
	}
	want := offset + limit
	chunk := max(want, profileFilteredChunk)
	kept := []SourceItem{}
	for read := 0; len(kept) < want; {
		raw, err := s.sourceItemsForKind(ctx, filter, query, chunk, read)
		if err != nil {
			return nil, err
		}
		survivors, err := s.visibleSourceBatchLocked(ctx, filter, query.ProfileID, visibility, raw)
		if err != nil {
			return nil, err
		}
		kept = append(kept, survivors...)
		if len(raw) < chunk {
			break
		}
		read += chunk
		chunk = profileFilteredChunk
	}
	return pageOf(kept, limit, offset), nil
}

type sourceProfileVisibility struct {
	watched   map[MediaID]bool
	muted     bool
	calendar  bool
	relations map[LibraryID]*sql.DB
	seen      map[string]bool
}

func (s *Store) sourceProfileVisibilityLocked(ctx context.Context, query SourceQuery) (*sourceProfileVisibility, error) {
	if query.ProfileID == "" || strings.TrimSpace(query.Query) != "" {
		return nil, nil
	}
	// A smart playlist applies both filters before its rule limit (CORE-2771).
	if query.Kind == "smart-collection" && s.isSmartRuleCollectionLocked(ctx, query.Value) {
		return nil, nil
	}
	watched, err := s.hiddenWatchedLocked(ctx, query)
	if err != nil {
		return nil, err
	}
	muted, err := s.profileHasMutesLocked(ctx, query.ProfileID)
	if err != nil || watched == nil && !muted {
		return nil, err
	}
	visibility := &sourceProfileVisibility{
		watched:  watched,
		muted:    muted,
		calendar: query.Kind == "calendar",
		seen:     make(map[string]bool),
	}
	// The legacy queue read uses the same main-catalog mute lookup as queueItemsProjection.
	if muted && query.Kind != "queue" {
		visibility.relations = make(map[LibraryID]*sql.DB)
		for _, plane := range s.unsealedEncryptedPlanesLocked() {
			visibility.relations[plane.libraryID] = plane.reader
		}
	}
	return visibility, nil
}

func (s *Store) visibleSourceBatchLocked(ctx context.Context, filter LibraryFilter, profileID ProfileID, visibility *sourceProfileVisibility, items []SourceItem) ([]SourceItem, error) {
	if visibility == nil {
		return items, nil
	}
	if visibility.muted {
		var err error
		items, err = s.applySourceMutesLocked(ctx, filter, profileID, visibility.relations, items)
		if err != nil {
			return nil, err
		}
	}
	if visibility.watched != nil {
		items = dropWatched(items, visibility.watched)
	}
	// A row that moved down between chunk reads comes back in the next chunk.
	// Calendar entries can legitimately project multiple future dates for one show ID.
	return slices.DeleteFunc(items, func(item SourceItem) bool {
		key := string(item.ID)
		if visibility.calendar {
			key += "\x00" + item.Subtitle["en"]
		}
		seen := visibility.seen[key]
		visibility.seen[key] = true
		return seen
	}), nil
}

// applySourceMutesLocked evaluates each item's relations beside its catalog
// row, then restores source order with the surviving membership annotations.
func (s *Store) applySourceMutesLocked(ctx context.Context, filter LibraryFilter, profileID ProfileID, readers map[LibraryID]*sql.DB, items []SourceItem) ([]SourceItem, error) {
	if len(readers) == 0 {
		return s.applyMuteFilterLocked(ctx, s.catalogR, profileID, filter, items)
	}
	byPlane := make(map[*sql.DB][]SourceItem)
	for _, item := range items {
		reader := readers[item.LibraryID]
		if reader == nil {
			reader = s.catalogR
		}
		byPlane[reader] = append(byPlane[reader], item)
	}
	type itemKey struct {
		library LibraryID
		id      MediaID
		kind    string
	}
	kept := make(map[itemKey]SourceItem, len(items))
	for reader, batch := range byPlane {
		batch, err := s.applyMuteFilterLocked(ctx, reader, profileID, filter, batch)
		if err != nil {
			return nil, err
		}
		for _, item := range batch {
			kept[itemKey{item.LibraryID, item.ID, item.Kind}] = item
		}
	}
	out := items[:0]
	for _, original := range items {
		if item, ok := kept[itemKey{original.LibraryID, original.ID, original.Kind}]; ok {
			out = append(out, item)
		}
	}
	return out, nil
}

// profileHasMutesLocked reports whether the Profile has any Mute. The caller holds s.mu.
func (s *Store) profileHasMutesLocked(ctx context.Context, profileID ProfileID) (bool, error) {
	var found bool
	err := s.eventsR.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM profile_mute WHERE profile_id = ?)`, profileID).Scan(&found)
	return found, err
}

// pageOf returns items[offset : offset+limit], clamped.
func pageOf(items []SourceItem, limit, offset int) []SourceItem {
	if offset >= len(items) {
		return []SourceItem{}
	}
	return items[offset:min(len(items), offset+limit)]
}

// effectiveBrowseWatchLocked returns the watch filter a browse runs with: the
// one it names, or unwatched when it names none and the Profile hides watched.
// The caller holds s.mu.
func (s *Store) effectiveBrowseWatchLocked(ctx context.Context, query LibraryBrowseQuery) (string, error) {
	if query.Watch != "" {
		return query.Watch, nil
	}
	hide, err := s.profileHideWatchedLocked(ctx, query.ProfileID)
	if err != nil || !hide {
		return "", err
	}
	return LibraryBrowseWatchUnwatched, nil
}
