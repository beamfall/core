package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const householdShareWatchActivityPrefix = "household.share_watch_activity."

func householdShareWatchActivityKey(profileID ProfileID) string {
	return householdShareWatchActivityPrefix + string(profileID)
}

func parseHouseholdConfigBool(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "1" || strings.EqualFold(trimmed, "true")
}

// HouseholdViewerActivity summarizes one opted-in household member's activity
// on a visible Media or Entity item.
type HouseholdViewerActivity struct {
	ProfileID      ProfileID `json:"profileID"`
	DisplayName    string    `json:"displayName"`
	Avatar         string    `json:"avatar,omitempty"`
	PictureURL     string    `json:"pictureURL,omitempty"`
	Watched        bool      `json:"watched"`
	Favorited      bool      `json:"favorited"`
	Rating         int       `json:"rating"`
	LastActivityAt time.Time `json:"lastActivityAt"`
}

// HouseholdWatchedSummary maps visible non-restricted Media and Entity IDs to
// the opted-in household members who watched, favorited, or rated them.
type HouseholdWatchedSummary struct {
	Enabled  bool                                   `json:"enabled"`
	ByMedia  map[MediaID][]HouseholdViewerActivity  `json:"byMedia"`
	ByEntity map[EntityID][]HouseholdViewerActivity `json:"byEntity"`
}

// ShareWatchActivity reports whether profileID has opted in to sharing its
// watch activity with other household profiles. Defaults to false.
func (s *Store) ShareWatchActivity(ctx context.Context, profileID ProfileID) (bool, error) {
	if profileID == "" {
		return false, ValidationError("profile ID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return false, err
	}
	var raw string
	err := s.catalogR.QueryRowContext(ctx,
		`SELECT value FROM server_config WHERE key = ?`,
		householdShareWatchActivityKey(profileID),
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return parseHouseholdConfigBool(raw), nil
}

// SetShareWatchActivity persists profileID's opt-in to sharing watch activity
// with other household profiles in server_config (zero schema migration).
func (s *Store) SetShareWatchActivity(ctx context.Context, profileID ProfileID, enabled bool) error {
	if profileID == "" {
		return ValidationError("profile ID is required")
	}
	profile, err := s.Profile(ctx, profileID)
	if err != nil {
		return err
	}
	if profile.Kind == ProfilePlayer {
		return ValidationError("player profile cannot share watch activity")
	}
	return s.setServerConfigValues(ctx, map[string]string{
		householdShareWatchActivityKey(profileID): boolToConfig(enabled),
	}, s.serverNow())
}

// SharedWatchProfiles returns all active non-player profiles (excluding
// excludeProfileID when non-empty) that have enabled watch-activity sharing.
func (s *Store) SharedWatchProfiles(ctx context.Context, excludeProfileID ProfileID) ([]Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	return s.sharedWatchProfilesLocked(ctx, excludeProfileID)
}

func (s *Store) sharedWatchProfilesLocked(ctx context.Context, excludeProfileID ProfileID) ([]Profile, error) {
	rows, err := s.catalogR.QueryContext(ctx,
		`SELECT key, value FROM server_config WHERE key LIKE ?`,
		householdShareWatchActivityPrefix+"%",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	optedIn := map[ProfileID]bool{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		if !parseHouseholdConfigBool(value) {
			continue
		}
		id := ProfileID(strings.TrimPrefix(key, householdShareWatchActivityPrefix))
		if id == "" || id == excludeProfileID {
			continue
		}
		optedIn[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(optedIn) == 0 {
		return []Profile{}, nil
	}

	profRows, err := s.catalogR.QueryContext(ctx,
		`SELECT id FROM profile WHERE disabled = 0 AND kind != ? ORDER BY sort_order, name, id`,
		ProfilePlayer,
	)
	if err != nil {
		return nil, err
	}
	defer profRows.Close()

	var matchingIDs []ProfileID
	for profRows.Next() {
		var id ProfileID
		if err := profRows.Scan(&id); err != nil {
			return nil, err
		}
		if optedIn[id] {
			matchingIDs = append(matchingIDs, id)
		}
	}
	if err := profRows.Err(); err != nil {
		return nil, err
	}

	profiles := make([]Profile, 0, len(matchingIDs))
	for _, id := range matchingIDs {
		profile, err := s.profileSQL(ctx, id)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, profile)
	}
	return profiles, nil
}

// HouseholdItemActivity returns watch/favorite/rating activity from other
// opted-in household profiles for a single visible Media or Entity.
//
// Hard privacy invariant: items in restricted libraries NEVER return household
// activity, even when filter.Revealed is true.
func (s *Store) HouseholdItemActivity(ctx context.Context, viewerProfileID ProfileID, filter LibraryFilter, mediaID MediaID, entityID EntityID) ([]HouseholdViewerActivity, error) {
	if (mediaID == "" && entityID == "") || (mediaID != "" && entityID != "") {
		return nil, ValidationError("exactly one of mediaID and entityID is required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}

	// Hard privacy invariant: restricted libraries never expose household activity.
	nonRestricted := filter
	nonRestricted.Revealed = false

	targetMediaIDs, ok, err := s.householdTargetMediaLocked(ctx, nonRestricted, mediaID, entityID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []HouseholdViewerActivity{}, nil
	}

	optedIn, err := s.sharedWatchProfilesLocked(ctx, viewerProfileID)
	if err != nil {
		return nil, err
	}
	if len(optedIn) == 0 {
		return []HouseholdViewerActivity{}, nil
	}

	profileByID := make(map[ProfileID]Profile, len(optedIn))
	profileArgs := make([]any, 0, len(optedIn))
	for _, p := range optedIn {
		profileByID[p.ID] = p
		profileArgs = append(profileArgs, p.ID)
	}
	profPH := sqlPlaceholders(len(optedIn))

	type agg struct {
		watched       bool
		favorited     bool
		rating        int
		entityRated   bool
		lastActivityM int64
	}
	byProfile := make(map[ProfileID]*agg, len(optedIn))
	ensure := func(id ProfileID) *agg {
		entry := byProfile[id]
		if entry == nil {
			entry = &agg{}
			byProfile[id] = entry
		}
		return entry
	}
	bumpTime := func(entry *agg, ts int64) {
		if ts > entry.lastActivityM {
			entry.lastActivityM = ts
		}
	}

	const chunkSize = 400
	for start := 0; start < len(targetMediaIDs); start += chunkSize {
		chunk := targetMediaIDs[start:min(start+chunkSize, len(targetMediaIDs))]
		mediaPH := sqlPlaceholders(len(chunk))
		args := make([]any, 0, len(profileArgs)+len(chunk))
		args = append(args, profileArgs...)
		for _, id := range chunk {
			args = append(args, id)
		}

		// #nosec G202 -- profPH and mediaPH are generated placeholders; every ID is bound.
		wRows, err := s.eventsR.QueryContext(ctx, `
			SELECT profile_id, MAX(COALESCE(last_played_at_ms, updated_at_ms))
			FROM playback_progress
			WHERE watched = 1 AND profile_id IN (`+profPH+`) AND media_id IN (`+mediaPH+`)
			GROUP BY profile_id
		`, args...)
		if err != nil {
			return nil, err
		}
		for wRows.Next() {
			var pid ProfileID
			var atMS int64
			if err := wRows.Scan(&pid, &atMS); err != nil {
				_ = wRows.Close()
				return nil, err
			}
			e := ensure(pid)
			e.watched = true
			bumpTime(e, atMS)
		}
		if err := wRows.Err(); err != nil {
			_ = wRows.Close()
			return nil, err
		}
		_ = wRows.Close()

		// #nosec G202 -- profPH and mediaPH are generated placeholders; every ID is bound.
		fRows, err := s.eventsR.QueryContext(ctx, `
			SELECT profile_id, MAX(favorited_at_ms)
			FROM media_favorite
			WHERE profile_id IN (`+profPH+`) AND media_id IN (`+mediaPH+`)
			GROUP BY profile_id
		`, args...)
		if err != nil {
			return nil, err
		}
		for fRows.Next() {
			var pid ProfileID
			var atMS int64
			if err := fRows.Scan(&pid, &atMS); err != nil {
				_ = fRows.Close()
				return nil, err
			}
			e := ensure(pid)
			e.favorited = true
			bumpTime(e, atMS)
		}
		if err := fRows.Err(); err != nil {
			_ = fRows.Close()
			return nil, err
		}
		_ = fRows.Close()

		// #nosec G202 -- profPH and mediaPH are generated placeholders; every ID is bound.
		rRows, err := s.eventsR.QueryContext(ctx, `
			SELECT profile_id, MAX(rating), MAX(rated_at_ms)
			FROM item_rating
			WHERE target_kind = 'media' AND profile_id IN (`+profPH+`) AND target_id IN (`+mediaPH+`)
			GROUP BY profile_id
		`, args...)
		if err != nil {
			return nil, err
		}
		for rRows.Next() {
			var pid ProfileID
			var rating int
			var atMS int64
			if err := rRows.Scan(&pid, &rating, &atMS); err != nil {
				_ = rRows.Close()
				return nil, err
			}
			e := ensure(pid)
			if !e.entityRated && rating > e.rating {
				e.rating = rating
			}
			bumpTime(e, atMS)
		}
		if err := rRows.Err(); err != nil {
			_ = rRows.Close()
			return nil, err
		}
		_ = rRows.Close()
	}

	if entityID != "" {
		args := append(slices.Clone(profileArgs), entityID)
		// #nosec G202 -- profPH is generated placeholders; every ID is bound.
		efRows, err := s.eventsR.QueryContext(ctx, `
			SELECT profile_id, favorited_at_ms
			FROM entity_favorite
			WHERE profile_id IN (`+profPH+`) AND entity_id = ?
		`, args...)
		if err != nil {
			return nil, err
		}
		for efRows.Next() {
			var pid ProfileID
			var atMS int64
			if err := efRows.Scan(&pid, &atMS); err != nil {
				_ = efRows.Close()
				return nil, err
			}
			e := ensure(pid)
			e.favorited = true
			bumpTime(e, atMS)
		}
		if err := efRows.Err(); err != nil {
			_ = efRows.Close()
			return nil, err
		}
		_ = efRows.Close()

		// #nosec G202 -- profPH is generated placeholders; every ID is bound.
		erRows, err := s.eventsR.QueryContext(ctx, `
			SELECT profile_id, rating, rated_at_ms
			FROM item_rating
			WHERE target_kind = 'entity' AND profile_id IN (`+profPH+`) AND target_id = ?
		`, args...)
		if err != nil {
			return nil, err
		}
		for erRows.Next() {
			var pid ProfileID
			var rating int
			var atMS int64
			if err := erRows.Scan(&pid, &rating, &atMS); err != nil {
				_ = erRows.Close()
				return nil, err
			}
			e := ensure(pid)
			e.rating = rating
			e.entityRated = true
			bumpTime(e, atMS)
		}
		if err := erRows.Err(); err != nil {
			_ = erRows.Close()
			return nil, err
		}
		_ = erRows.Close()
	}

	avatars, err := s.profileAvatarsLocked(ctx)
	if err != nil {
		return nil, err
	}
	pictures, err := s.profilePictureVersionsLocked(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]HouseholdViewerActivity, 0, len(byProfile))
	for pid, e := range byProfile {
		if !e.watched && !e.favorited && e.rating <= 0 {
			continue
		}
		prof, ok := profileByID[pid]
		if !ok {
			continue
		}
		out = append(out, HouseholdViewerActivity{
			ProfileID:      pid,
			DisplayName:    prof.Name,
			Avatar:         avatars[pid],
			PictureURL:     ProfilePictureURL(pid, pictures[pid]),
			Watched:        e.watched,
			Favorited:      e.favorited,
			Rating:         e.rating,
			LastActivityAt: time.UnixMilli(e.lastActivityM).UTC(),
		})
	}
	sortHouseholdViewerActivities(out)
	return out, nil
}

func sortHouseholdViewerActivities(items []HouseholdViewerActivity) {
	sort.Slice(items, func(i, j int) bool {
		if !items[i].LastActivityAt.Equal(items[j].LastActivityAt) {
			return items[i].LastActivityAt.After(items[j].LastActivityAt)
		}
		if items[i].DisplayName != items[j].DisplayName {
			return items[i].DisplayName < items[j].DisplayName
		}
		return items[i].ProfileID < items[j].ProfileID
	})
}

// HouseholdWatchedSummary returns a compact per-item map of opted-in household
// viewers across visible non-restricted Media and Entities. When no other
// active profile has opted in, it returns Enabled=false and empty maps with no
// engagement queries.
func (s *Store) HouseholdWatchedSummary(ctx context.Context, viewerProfileID ProfileID, filter LibraryFilter) (HouseholdWatchedSummary, error) {
	empty := HouseholdWatchedSummary{
		Enabled:  false,
		ByMedia:  map[MediaID][]HouseholdViewerActivity{},
		ByEntity: map[EntityID][]HouseholdViewerActivity{},
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return HouseholdWatchedSummary{}, err
	}

	optedIn, err := s.sharedWatchProfilesLocked(ctx, viewerProfileID)
	if err != nil {
		return HouseholdWatchedSummary{}, err
	}
	if len(optedIn) == 0 {
		return empty, nil
	}

	nonRestricted := filter
	nonRestricted.Revealed = false

	avatars, err := s.profileAvatarsLocked(ctx)
	if err != nil {
		return HouseholdWatchedSummary{}, err
	}
	pictures, err := s.profilePictureVersionsLocked(ctx)
	if err != nil {
		return HouseholdWatchedSummary{}, err
	}

	profileByID := make(map[ProfileID]Profile, len(optedIn))
	profileArgs := make([]any, 0, len(optedIn)*3)
	for _, p := range optedIn {
		profileByID[p.ID] = p
	}
	for range 3 {
		for _, p := range optedIn {
			profileArgs = append(profileArgs, p.ID)
		}
	}
	profPH := sqlPlaceholders(len(optedIn))

	type agg struct {
		watched       bool
		favorited     bool
		rating        int
		entityRated   bool
		lastActivityM int64
	}
	mediaEvents := map[MediaID]map[ProfileID]*agg{}
	ensureMedia := func(mid MediaID, pid ProfileID) *agg {
		pm := mediaEvents[mid]
		if pm == nil {
			pm = map[ProfileID]*agg{}
			mediaEvents[mid] = pm
		}
		entry := pm[pid]
		if entry == nil {
			entry = &agg{}
			pm[pid] = entry
		}
		return entry
	}

	// #nosec G202 -- profPH is generated placeholders; every profile ID is bound.
	mRows, err := s.eventsR.QueryContext(ctx, `
		SELECT profile_id, media_id, MAX(watched_flag), MAX(fav_flag), MAX(rating_val), MAX(at_ms)
		FROM (
			SELECT profile_id, media_id, 1 AS watched_flag, 0 AS fav_flag, 0 AS rating_val, COALESCE(last_played_at_ms, updated_at_ms) AS at_ms
			FROM playback_progress
			WHERE watched = 1 AND profile_id IN (`+profPH+`)
			UNION ALL
			SELECT profile_id, media_id, 0, 1, 0, favorited_at_ms
			FROM media_favorite
			WHERE profile_id IN (`+profPH+`)
			UNION ALL
			SELECT profile_id, target_id AS media_id, 0, 0, rating, rated_at_ms
			FROM item_rating
			WHERE target_kind = 'media' AND profile_id IN (`+profPH+`)
		)
		GROUP BY profile_id, media_id
	`, profileArgs...)
	if err != nil {
		return HouseholdWatchedSummary{}, err
	}
	candidateMediaIDs := make([]MediaID, 0)
	for mRows.Next() {
		var pid ProfileID
		var mid MediaID
		var w, f, r int
		var atMS int64
		if err := mRows.Scan(&pid, &mid, &w, &f, &r, &atMS); err != nil {
			_ = mRows.Close()
			return HouseholdWatchedSummary{}, err
		}
		if _, exists := mediaEvents[mid]; !exists {
			candidateMediaIDs = append(candidateMediaIDs, mid)
		}
		e := ensureMedia(mid, pid)
		if w != 0 {
			e.watched = true
		}
		if f != 0 {
			e.favorited = true
		}
		if r > e.rating {
			e.rating = r
		}
		if atMS > e.lastActivityM {
			e.lastActivityM = atMS
		}
	}
	if err := mRows.Err(); err != nil {
		_ = mRows.Close()
		return HouseholdWatchedSummary{}, err
	}
	_ = mRows.Close()

	entityEvents := map[EntityID]map[ProfileID]*agg{}
	ensureEntity := func(eid EntityID, pid ProfileID) *agg {
		pm := entityEvents[eid]
		if pm == nil {
			pm = map[ProfileID]*agg{}
			entityEvents[eid] = pm
		}
		entry := pm[pid]
		if entry == nil {
			entry = &agg{}
			pm[pid] = entry
		}
		return entry
	}
	entityArgs := make([]any, 0, len(optedIn)*2)
	for range 2 {
		for _, p := range optedIn {
			entityArgs = append(entityArgs, p.ID)
		}
	}
	// #nosec G202 -- profPH is generated placeholders; every profile ID is bound.
	eRows, err := s.eventsR.QueryContext(ctx, `
		SELECT profile_id, entity_id, MAX(fav_flag), MAX(rating_val), MAX(at_ms)
		FROM (
			SELECT profile_id, entity_id, 1 AS fav_flag, 0 AS rating_val, favorited_at_ms AS at_ms
			FROM entity_favorite
			WHERE profile_id IN (`+profPH+`)
			UNION ALL
			SELECT profile_id, target_id AS entity_id, 0, rating, rated_at_ms
			FROM item_rating
			WHERE target_kind = 'entity' AND profile_id IN (`+profPH+`)
		)
		GROUP BY profile_id, entity_id
	`, entityArgs...)
	if err != nil {
		return HouseholdWatchedSummary{}, err
	}
	for eRows.Next() {
		var pid ProfileID
		var eid EntityID
		var f, r int
		var atMS int64
		if err := eRows.Scan(&pid, &eid, &f, &r, &atMS); err != nil {
			_ = eRows.Close()
			return HouseholdWatchedSummary{}, err
		}
		e := ensureEntity(eid, pid)
		if f != 0 {
			e.favorited = true
		}
		if r > 0 {
			e.rating = r
			e.entityRated = true
		}
		if atMS > e.lastActivityM {
			e.lastActivityM = atMS
		}
	}
	if err := eRows.Err(); err != nil {
		_ = eRows.Close()
		return HouseholdWatchedSummary{}, err
	}
	_ = eRows.Close()

	buildList := func(pm map[ProfileID]*agg) []HouseholdViewerActivity {
		list := make([]HouseholdViewerActivity, 0, len(pm))
		for pid, e := range pm {
			if !e.watched && !e.favorited && e.rating <= 0 {
				continue
			}
			prof, ok := profileByID[pid]
			if !ok {
				continue
			}
			list = append(list, HouseholdViewerActivity{
				ProfileID:      pid,
				DisplayName:    prof.Name,
				Avatar:         avatars[pid],
				PictureURL:     ProfilePictureURL(pid, pictures[pid]),
				Watched:        e.watched,
				Favorited:      e.favorited,
				Rating:         e.rating,
				LastActivityAt: time.UnixMilli(e.lastActivityM).UTC(),
			})
		}
		sortHouseholdViewerActivities(list)
		return list
	}

	byMedia := map[MediaID][]HouseholdViewerActivity{}
	visibleMediaList := make([]MediaID, 0)
	if len(candidateMediaIDs) > 0 {
		visible, err := s.visibleMediaBatchSQL(ctx, candidateMediaIDs, nonRestricted)
		if err != nil {
			return HouseholdWatchedSummary{}, err
		}
		extras, err := s.extraMediaIDsSQL(ctx, candidateMediaIDs)
		if err != nil {
			return HouseholdWatchedSummary{}, err
		}
		for _, mid := range candidateMediaIDs {
			if _, ok := visible[mid]; !ok || extras[mid] {
				continue
			}
			visibleMediaList = append(visibleMediaList, mid)
			if list := buildList(mediaEvents[mid]); len(list) > 0 {
				byMedia[mid] = list
			}
		}
	}

	// Map visible media up to direct container entities and parent containers.
	if len(visibleMediaList) > 0 {
		mediaToEntities := map[MediaID][]EntityID{}
		directEntities := make([]EntityID, 0)
		seenDirect := map[EntityID]bool{}
		const chunkSize = 400
		for start := 0; start < len(visibleMediaList); start += chunkSize {
			chunk := visibleMediaList[start:min(start+chunkSize, len(visibleMediaList))]
			ph := sqlPlaceholders(len(chunk))
			args := make([]any, 0, len(chunk))
			for _, id := range chunk {
				args = append(args, id)
			}
			// #nosec G202 -- ph is generated placeholders; every media ID is bound.
			rRows, err := s.catalogR.QueryContext(ctx, `
				SELECT DISTINCT from_entity_id, to_media_id
				FROM entity_relation
				WHERE to_media_id IN (`+ph+`) AND from_entity_id IS NOT NULL
			`, args...)
			if err != nil {
				return HouseholdWatchedSummary{}, err
			}
			for rRows.Next() {
				var eid EntityID
				var mid MediaID
				if err := rRows.Scan(&eid, &mid); err != nil {
					_ = rRows.Close()
					return HouseholdWatchedSummary{}, err
				}
				mediaToEntities[mid] = append(mediaToEntities[mid], eid)
				if !seenDirect[eid] {
					seenDirect[eid] = true
					directEntities = append(directEntities, eid)
				}
			}
			if err := rRows.Err(); err != nil {
				_ = rRows.Close()
				return HouseholdWatchedSummary{}, err
			}
			_ = rRows.Close()
		}

		// Climb parent entity relations (e.g. season -> series) so container cards
		// reflect activity on descendant items.
		parentMap := map[EntityID][]EntityID{}
		if len(directEntities) > 0 {
			var parentEdges []MuteTreeEdge
			if s.muteParentRelations != nil {
				parentEdges = s.muteParentRelations()
			}
			frontier := slices.Clone(directEntities)
			visited := map[EntityID]bool{}
			for _, id := range frontier {
				visited[id] = true
			}
			for depth := 0; depth < 4 && len(frontier) > 0; depth++ {
				nextFrontier := make([]EntityID, 0)
				for start := 0; start < len(frontier); start += chunkSize {
					chunk := frontier[start:min(start+chunkSize, len(frontier))]
					ph := sqlPlaceholders(len(chunk))
					args := make([]any, 0, len(chunk))
					for _, id := range chunk {
						args = append(args, id)
					}
					// #nosec G202 -- ph is generated placeholders; every entity ID is bound.
					pRows, err := s.catalogR.QueryContext(ctx, `
						SELECT r.from_entity_id, r.relation, r.to_entity_id, child.kind, child.library_id, parent.kind, parent.library_id
						FROM entity_relation r
						JOIN entity child ON child.id = r.from_entity_id
						JOIN entity parent ON parent.id = r.to_entity_id
						WHERE r.from_entity_id IN (`+ph+`)
						  AND r.to_entity_id IS NOT NULL
						  AND child.trashed_at_ms IS NULL
						  AND parent.trashed_at_ms IS NULL
					`, args...)
					if err != nil {
						return HouseholdWatchedSummary{}, err
					}
					for pRows.Next() {
						var childID, parentID EntityID
						var rel, childKind, parentKind string
						var childLib, parentLib LibraryID
						if err := pRows.Scan(&childID, &rel, &parentID, &childKind, &childLib, &parentKind, &parentLib); err != nil {
							_ = pRows.Close()
							return HouseholdWatchedSummary{}, err
						}
						allowed := childLib == parentLib
						if len(parentEdges) > 0 {
							allowed = false
							for _, edge := range parentEdges {
								if edge.Relation != rel {
									continue
								}
								if edge.ChildKind == "" && edge.ParentKind == "" && childKind == parentKind {
									allowed = true
									break
								}
								if edge.ChildKind == childKind && edge.ParentKind == parentKind {
									allowed = true
									break
								}
							}
						}
						if !allowed {
							continue
						}
						parentMap[childID] = append(parentMap[childID], parentID)
						if !visited[parentID] {
							visited[parentID] = true
							nextFrontier = append(nextFrontier, parentID)
						}
					}
					if err := pRows.Err(); err != nil {
						_ = pRows.Close()
						return HouseholdWatchedSummary{}, err
					}
					_ = pRows.Close()
				}
				frontier = nextFrontier
			}
		}

		// Collect all ancestor entities reachable from each visible media item and
		// merge media viewer signals into entityEvents.
		for _, mid := range visibleMediaList {
			pm := mediaEvents[mid]
			if len(pm) == 0 {
				continue
			}
			reached := map[EntityID]bool{}
			queue := slices.Clone(mediaToEntities[mid])
			for len(queue) > 0 {
				eid := queue[0]
				queue = queue[1:]
				if reached[eid] {
					continue
				}
				reached[eid] = true
				queue = append(queue, parentMap[eid]...)
			}
			for eid := range reached {
				for pid, mAgg := range pm {
					eAgg := ensureEntity(eid, pid)
					if mAgg.watched {
						eAgg.watched = true
					}
					if mAgg.favorited {
						eAgg.favorited = true
					}
					if !eAgg.entityRated && mAgg.rating > eAgg.rating {
						eAgg.rating = mAgg.rating
					}
					if mAgg.lastActivityM > eAgg.lastActivityM {
						eAgg.lastActivityM = mAgg.lastActivityM
					}
				}
			}
		}
	}

	byEntity := map[EntityID][]HouseholdViewerActivity{}
	for eid, pm := range entityEvents {
		if _, err := s.visibleEntitySQL(ctx, eid, nonRestricted); err != nil {
			if isHouseholdTargetMissingErr(err) {
				continue
			}
			return HouseholdWatchedSummary{}, err
		}
		if list := buildList(pm); len(list) > 0 {
			byEntity[eid] = list
		}
	}

	return HouseholdWatchedSummary{
		Enabled:  true,
		ByMedia:  byMedia,
		ByEntity: byEntity,
	}, nil
}

func isHouseholdTargetMissingErr(err error) bool {
	if err == nil {
		return false
	}
	var verr ValidationError
	return errors.As(err, &verr) ||
		errors.Is(err, sql.ErrNoRows) ||
		errors.Is(err, errVisibleEntityNotFound) ||
		errors.Is(err, errPlaneMediaNotFound)
}

func (s *Store) householdTargetMediaLocked(ctx context.Context, nonRestricted LibraryFilter, mediaID MediaID, entityID EntityID) ([]MediaID, bool, error) {
	if mediaID != "" {
		media, err := s.visibleMediaSQL(ctx, mediaID, nonRestricted)
		if err != nil {
			if isHouseholdTargetMissingErr(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
		lib, err := s.libraryByIDLocked(ctx, media.LibraryID)
		if err != nil {
			return nil, false, err
		}
		if lib.IsRestricted {
			return nil, false, nil
		}
		return []MediaID{media.ID}, true, nil
	}

	plane, err := s.catalogPlaneForEntityLocked(ctx, entityID)
	if err != nil {
		if isHouseholdTargetMissingErr(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	entity, err := s.visibleEntitySQLFrom(ctx, plane.reader, entityID, nonRestricted)
	if err != nil {
		if isHouseholdTargetMissingErr(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	lib, err := s.libraryByIDLocked(ctx, entity.LibraryID)
	if err != nil {
		return nil, false, err
	}
	if lib.IsRestricted {
		return nil, false, nil
	}

	entityIDs := []string{string(entityID)}
	if s.muteParentRelations != nil {
		edges := s.muteParentRelations()
		if len(edges) > 0 {
			desc, err := entityTreeDescendants(ctx, plane.reader, entityIDs, edges)
			if err != nil {
				return nil, false, err
			}
			for id := range desc {
				entityIDs = append(entityIDs, id)
			}
		}
	} else {
		// #nosec G202 -- depth cap is an integer constant; IDs are bound.
		rows, err := plane.reader.QueryContext(ctx, `
			WITH RECURSIVE subtree(id, depth) AS (
				SELECT id, 0 FROM entity WHERE id = ? AND trashed_at_ms IS NULL
				UNION
				SELECT child.id, subtree.depth + 1
				FROM entity_relation r
				JOIN subtree ON subtree.id = r.to_entity_id
				JOIN entity child ON child.id = r.from_entity_id
				WHERE child.library_id = ? AND child.trashed_at_ms IS NULL AND subtree.depth < `+strconv.Itoa(muteDescendantDepthCap)+`
			)
			SELECT DISTINCT id FROM subtree WHERE depth > 0
		`, entityID, entity.LibraryID)
		if err != nil {
			return nil, false, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, false, err
			}
			entityIDs = append(entityIDs, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, false, err
		}
		_ = rows.Close()
	}

	placeholders := sqlPlaceholders(len(entityIDs))
	args := make([]any, 0, len(entityIDs))
	for _, id := range entityIDs {
		args = append(args, id)
	}
	// #nosec G202 -- placeholders is generated placeholders; every entity ID is bound.
	mRows, err := plane.reader.QueryContext(ctx, `
		SELECT DISTINCT to_media_id
		FROM entity_relation
		WHERE from_entity_id IN (`+placeholders+`) AND to_media_id IS NOT NULL
	`, args...)
	if err != nil {
		return nil, false, err
	}
	var candidateIDs []MediaID
	for mRows.Next() {
		var id MediaID
		if err := mRows.Scan(&id); err != nil {
			_ = mRows.Close()
			return nil, false, err
		}
		candidateIDs = append(candidateIDs, id)
	}
	if err := mRows.Err(); err != nil {
		_ = mRows.Close()
		return nil, false, err
	}
	_ = mRows.Close()

	if len(candidateIDs) == 0 {
		return nil, true, nil
	}
	visible, err := s.visibleMediaBatchSQL(ctx, candidateIDs, nonRestricted)
	if err != nil {
		return nil, false, err
	}
	extras, err := s.extraMediaIDsSQL(ctx, candidateIDs)
	if err != nil {
		return nil, false, err
	}
	out := make([]MediaID, 0, len(visible))
	for _, id := range candidateIDs {
		if _, ok := visible[id]; ok && !extras[id] {
			out = append(out, id)
		}
	}
	return out, true, nil
}

// familyEnjoyingItemsLocked backs the "family-enjoying" ("Enjoyed by Family")
// built-in Home shelf. It aggregates recent completed plays, favorites, and
// high ratings (>= 4) across other opted-in household profiles, filtered to
// visible non-trashed, non-restricted media respecting filter and certification.
func (s *Store) familyEnjoyingItemsLocked(ctx context.Context, filter LibraryFilter, query SourceQuery, limit, offset int) ([]SourceItem, error) {
	if limit == 0 {
		return []SourceItem{}, nil
	}
	offset = max(offset, 0)

	// Hard privacy invariant: restricted libraries never surface on family shelves.
	nonRestricted := filter
	nonRestricted.Revealed = false

	optedIn, err := s.sharedWatchProfilesLocked(ctx, query.ProfileID)
	if err != nil {
		return nil, err
	}
	if len(optedIn) == 0 {
		return []SourceItem{}, nil
	}

	profileNames := make(map[ProfileID]string, len(optedIn))
	profileArgs := make([]any, 0, len(optedIn)*3)
	for _, p := range optedIn {
		profileNames[p.ID] = p.Name
	}
	for range 3 {
		for _, p := range optedIn {
			profileArgs = append(profileArgs, p.ID)
		}
	}
	profPH := sqlPlaceholders(len(optedIn))

	// #nosec G202 -- profPH is generated placeholders; every profile ID is bound.
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT profile_id, media_id, MAX(at_ms) AS last_at_ms, MAX(loved) AS is_loved
		FROM (
			SELECT profile_id, media_id, COALESCE(last_played_at_ms, updated_at_ms) AS at_ms, 0 AS loved
			FROM playback_progress
			WHERE watched = 1 AND profile_id IN (`+profPH+`)
			UNION ALL
			SELECT profile_id, media_id, favorited_at_ms AS at_ms, 1 AS loved
			FROM media_favorite
			WHERE profile_id IN (`+profPH+`)
			UNION ALL
			SELECT profile_id, target_id AS media_id, rated_at_ms AS at_ms, 1 AS loved
			FROM item_rating
			WHERE target_kind = 'media' AND rating >= 4 AND profile_id IN (`+profPH+`)
		)
		GROUP BY profile_id, media_id
		ORDER BY last_at_ms DESC, media_id, profile_id
	`, profileArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type mediaActivity struct {
		mediaID       MediaID
		profiles      []ProfileID
		latestProfile ProfileID
		firstLover    ProfileID
	}
	byMedia := map[MediaID]*mediaActivity{}
	ordered := make([]*mediaActivity, 0)
	for rows.Next() {
		var pid ProfileID
		var mid MediaID
		var lastAtMS int64
		var isLoved int
		if err := rows.Scan(&pid, &mid, &lastAtMS, &isLoved); err != nil {
			return nil, err
		}
		_ = lastAtMS
		entry := byMedia[mid]
		if entry == nil {
			entry = &mediaActivity{
				mediaID:       mid,
				latestProfile: pid,
			}
			byMedia[mid] = entry
			ordered = append(ordered, entry)
		}
		if !slices.Contains(entry.profiles, pid) {
			entry.profiles = append(entry.profiles, pid)
		}
		if isLoved != 0 && entry.firstLover == "" {
			entry.firstLover = pid
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ordered) == 0 {
		return []SourceItem{}, nil
	}

	items := []SourceItem{}
	remainingSkip := offset
	for start := 0; start < len(ordered); start += engagementFilterBatch {
		chunk := ordered[start:min(start+engagementFilterBatch, len(ordered))]
		ids := make([]MediaID, len(chunk))
		for i, c := range chunk {
			ids[i] = c.mediaID
		}
		visible, err := s.visibleMediaBatchSQL(ctx, ids, nonRestricted)
		if err != nil {
			return nil, err
		}
		extras, err := s.extraMediaIDsSQL(ctx, ids)
		if err != nil {
			return nil, err
		}
		incomplete, err := s.incompleteMediaIDsSQL(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, c := range chunk {
			media, ok := visible[c.mediaID]
			if !ok || extras[c.mediaID] || incomplete[c.mediaID] {
				continue
			}
			if remainingSkip > 0 {
				remainingSkip--
				continue
			}
			items = append(items, SourceItem{
				ID:              media.ID,
				Kind:            "media",
				Title:           media.Title,
				LibraryID:       media.LibraryID,
				MediaClass:      media.Class,
				Year:            media.Year,
				DurationSeconds: media.DurationSeconds,
				Summary:         mediaDurationSummary(media.DurationSeconds),
				Subtitle:        map[string]string{"en": formatFamilyEnjoyingSubtitle(profileNames, c.profiles, c.latestProfile, c.firstLover, media.Class)},
			})
			if limit > 0 && len(items) == limit {
				return items, nil
			}
		}
	}
	return items, nil
}

func formatFamilyEnjoyingSubtitle(profileNames map[ProfileID]string, profiles []ProfileID, latestProfile, firstLover ProfileID, class MediaClass) string {
	loved := firstLover != ""
	primaryID := latestProfile
	if loved {
		primaryID = firstLover
	}
	name := profileNames[primaryID]
	if name == "" {
		name = string(primaryID)
	}
	verb := "Watched"
	if loved {
		verb = "Loved"
	} else if class == MediaClassAudio {
		verb = "Listened"
	}
	subtitle := verb + " by " + name
	if len(profiles) > 1 {
		subtitle += fmt.Sprintf(" +%d", len(profiles)-1)
	}
	return subtitle
}
