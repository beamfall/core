package graph

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/store"
)

const (
	stationPresetTimeOfDay           = "time-of-day"
	stationPresetForgottenFavorites  = "forgotten-favorites"
	stationPresetDeepCuts            = "deep-cuts"
	stationPresetHeavyRotation       = "heavy-rotation"
	stationPresetLibraryNeighborhood = "library-neighborhoods"
	stationPresetNeighborhoodPrefix  = "library-neighborhood:"
)

const (
	stationPresetHistoryCap     = 150
	stationPresetBrowseCap      = 250
	stationForgottenMinPlays    = 2
	stationForgottenAgeHours    = 24 * 14
	stationNeighborhoodEntities = 8
)

// collectPresetStationCandidates builds a candidate pool for one of the
// zero-setup Auto-Curated Smart Station presets. Every read runs strictly
// through the sealed-free music filter and the acting Profile's own history.
func (h *Handler) collectPresetStationCandidates(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	seed stationSeed,
	rules stationRules,
	tuning stationTuning,
	queued map[store.MediaID]bool,
	rankSeed uint64,
	now time.Time,
) (stationPool, error) {
	pool := newStationPool(seed)
	presetID := strings.TrimSpace(seed.id)
	switch {
	case presetID == stationPresetTimeOfDay || strings.HasPrefix(presetID, stationPresetTimeOfDay+":"):
		return h.collectTimeOfDayPreset(ctx, scope, filter, pool, rules, tuning, queued, rankSeed, now)
	case presetID == stationPresetForgottenFavorites:
		return h.collectForgottenFavoritesPreset(ctx, scope, filter, pool, rules, queued, rankSeed, now)
	case presetID == stationPresetDeepCuts:
		return h.collectDeepCutsPreset(ctx, scope, filter, pool, rules, queued, rankSeed)
	case presetID == stationPresetHeavyRotation:
		return h.collectHeavyRotationPreset(ctx, scope, filter, pool, rules, queued, rankSeed)
	case presetID == stationPresetLibraryNeighborhood || strings.HasPrefix(presetID, stationPresetNeighborhoodPrefix):
		targetEntity := store.EntityID(strings.TrimPrefix(presetID, stationPresetNeighborhoodPrefix))
		if presetID == stationPresetLibraryNeighborhood {
			targetEntity = ""
		}
		return h.collectLibraryNeighborhoodPreset(ctx, scope, filter, pool, rules, queued, rankSeed, targetEntity)
	default:
		return pool, clientError("unknown station seed")
	}
}

func timeOfDayWindow(seedID string, tuning stationTuning, now time.Time) string {
	if suffix := strings.TrimPrefix(seedID, stationPresetTimeOfDay+":"); suffix != seedID && suffix != "" {
		return suffix
	}
	hour := now.Local().Hour()
	if tuning.HourOfDay != nil && *tuning.HourOfDay >= 0 && *tuning.HourOfDay <= 23 {
		hour = *tuning.HourOfDay
	}
	switch {
	case hour >= 6 && hour < 12:
		return "morning"
	case hour >= 12 && hour < 18:
		return "afternoon"
	case hour >= 18 && hour < 23:
		return "evening"
	default:
		return "late-night"
	}
}

func (h *Handler) collectTimeOfDayPreset(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	pool stationPool,
	rules stationRules,
	tuning stationTuning,
	queued map[store.MediaID]bool,
	rankSeed uint64,
	now time.Time,
) (stationPool, error) {
	pool.presetKind = stationPresetTimeOfDay
	pool.presetSlot = timeOfDayWindow(pool.seed.id, tuning, now)

	history, visibleHistory, err := h.store.ProfilePlayedMedia(ctx, scope.ProfileID, filter, stationPresetHistoryCap)
	if err != nil {
		return pool, err
	}
	var seedIDs []store.MediaID
	for _, sig := range history {
		if m, ok := visibleHistory[sig.MediaID]; ok && !queued[m.ID] && rules.admitsFields(m.Year, m.DurationSeconds) {
			seedIDs = append(seedIDs, m.ID)
		}
	}
	libraryIDs, err := h.stationLibraryMediaIDs(ctx, filter, stationPresetBrowseCap, rankSeed)
	if err != nil {
		return pool, err
	}
	seedIDs = append(seedIDs, libraryIDs...)
	seedIDs = sampleStationIDs(dedupeMediaIDs(seedIDs), stationSeedMediaCap, rankSeed)
	return h.populateStationPoolFromSeedIDs(ctx, scope, filter, pool, seedIDs, rules, queued, rankSeed)
}

func (h *Handler) collectForgottenFavoritesPreset(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	pool stationPool,
	rules stationRules,
	queued map[store.MediaID]bool,
	rankSeed uint64,
	now time.Time,
) (stationPool, error) {
	pool.presetKind = stationPresetForgottenFavorites
	history, visible, err := h.store.ProfilePlayedMedia(ctx, scope.ProfileID, filter, stationPresetHistoryCap)
	if err != nil {
		return pool, err
	}
	cutoff := now.Add(-time.Duration(stationForgottenAgeHours) * time.Hour)
	type candidate struct {
		id     store.MediaID
		plays  int
		played time.Time
	}
	var forgotten []candidate
	var fallback []candidate
	for _, sig := range history {
		m, ok := visible[sig.MediaID]
		if !ok || queued[m.ID] || !rules.admitsFields(m.Year, m.DurationSeconds) {
			continue
		}
		if sig.PlayCount >= stationForgottenMinPlays || sig.Completed {
			entry := candidate{id: m.ID, plays: max(1, sig.PlayCount), played: sig.LastPlayedAt}
			if !sig.LastPlayedAt.IsZero() && sig.LastPlayedAt.Before(cutoff) {
				forgotten = append(forgotten, entry)
			} else {
				fallback = append(fallback, entry)
			}
		}
	}
	picked := forgotten
	if len(picked) == 0 {
		picked = fallback
	}
	sort.Slice(picked, func(i, j int) bool {
		if picked[i].plays != picked[j].plays {
			return picked[i].plays > picked[j].plays
		}
		if !picked[i].played.Equal(picked[j].played) {
			return picked[i].played.Before(picked[j].played)
		}
		return picked[i].id < picked[j].id
	})
	seedIDs := make([]store.MediaID, 0, len(picked))
	for _, entry := range picked {
		seedIDs = append(seedIDs, entry.id)
		pool.presetPriority[entry.id] = 3.0 + float64(min(entry.plays, 10))*0.3
	}
	if len(seedIDs) == 0 {
		// Fall back to visible library tracks when the listener has no play history yet.
		seedIDs, err = h.stationLibraryMediaIDs(ctx, filter, stationPresetBrowseCap, rankSeed)
		if err != nil {
			return pool, err
		}
	}
	return h.populateStationPoolFromSeedIDs(ctx, scope, filter, pool, seedIDs, rules, queued, rankSeed)
}

func (h *Handler) collectDeepCutsPreset(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	pool stationPool,
	rules stationRules,
	queued map[store.MediaID]bool,
	rankSeed uint64,
) (stationPool, error) {
	pool.presetKind = stationPresetDeepCuts
	catalogIDs, err := h.stationLibraryMediaIDs(ctx, filter, stationPresetBrowseCap, rankSeed)
	if err != nil {
		return pool, err
	}
	eng, err := h.store.StationEngagement(ctx, scope.ProfileID, filter, catalogIDs)
	if err != nil {
		return pool, err
	}
	var unplayed []store.MediaID
	var rare []store.MediaID
	for _, id := range catalogIDs {
		sig, ok := eng[id]
		if !ok || (sig.PlayCount == 0 && !sig.Completed) {
			unplayed = append(unplayed, id)
			pool.presetPriority[id] = 3.5
		} else if sig.PlayCount <= 1 {
			rare = append(rare, id)
			pool.presetPriority[id] = 1.5
		}
	}
	seedIDs := append(unplayed, rare...)
	if len(seedIDs) == 0 {
		seedIDs = catalogIDs
	}
	seedIDs = sampleStationIDs(seedIDs, stationSeedMediaCap, rankSeed)
	return h.populateStationPoolFromSeedIDs(ctx, scope, filter, pool, seedIDs, rules, queued, rankSeed)
}

func (h *Handler) collectHeavyRotationPreset(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	pool stationPool,
	rules stationRules,
	queued map[store.MediaID]bool,
	rankSeed uint64,
) (stationPool, error) {
	pool.presetKind = stationPresetHeavyRotation
	history, visible, err := h.store.ProfilePlayedMedia(ctx, scope.ProfileID, filter, stationPresetHistoryCap)
	if err != nil {
		return pool, err
	}
	sort.Slice(history, func(i, j int) bool {
		if history[i].PlayCount != history[j].PlayCount {
			return history[i].PlayCount > history[j].PlayCount
		}
		if !history[i].LastPlayedAt.Equal(history[j].LastPlayedAt) {
			return history[i].LastPlayedAt.After(history[j].LastPlayedAt)
		}
		return history[i].MediaID < history[j].MediaID
	})
	seedIDs := make([]store.MediaID, 0, len(history))
	for _, sig := range history {
		m, ok := visible[sig.MediaID]
		if !ok || queued[m.ID] || !rules.admitsFields(m.Year, m.DurationSeconds) {
			continue
		}
		seedIDs = append(seedIDs, m.ID)
		pool.presetPriority[m.ID] = 3.0 + float64(min(sig.PlayCount, 12))*0.35
	}
	if len(seedIDs) == 0 {
		seedIDs, err = h.stationLibraryMediaIDs(ctx, filter, stationPresetBrowseCap, rankSeed)
		if err != nil {
			return pool, err
		}
	}
	return h.populateStationPoolFromSeedIDs(ctx, scope, filter, pool, seedIDs, rules, queued, rankSeed)
}

func (h *Handler) collectLibraryNeighborhoodPreset(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	pool stationPool,
	rules stationRules,
	queued map[store.MediaID]bool,
	rankSeed uint64,
	targetEntity store.EntityID,
) (stationPool, error) {
	pool.presetKind = stationPresetLibraryNeighborhood
	if targetEntity != "" {
		items, err := h.stationEntityMedia(ctx, scope, filter, targetEntity, func(it store.SourceItem) bool {
			return !queued[it.ID] && rules.admitsFields(it.Year, it.DurationSeconds)
		})
		if err != nil {
			return pool, clientError("unknown station seed")
		}
		seedIDs := make([]store.MediaID, 0, len(items))
		for _, it := range items {
			seedIDs = append(seedIDs, it.ID)
		}
		pool.seedEntity = targetEntity
		return h.populateStationPoolFromSeedIDs(ctx, scope, filter, pool, seedIDs, rules, queued, rankSeed)
	}
	catalogIDs, err := h.stationLibraryMediaIDs(ctx, filter, stationPresetBrowseCap, rankSeed)
	if err != nil {
		return pool, err
	}
	if len(catalogIDs) == 0 {
		return pool, nil
	}
	links, err := h.store.MediaEntityLinks(ctx, catalogIDs)
	if err != nil {
		return pool, err
	}
	archetypeOf := h.stationArchetypeLookup(ctx)
	counts := map[store.EntityID]float64{}
	titles := map[store.EntityID]string{}
	for _, mid := range catalogIDs {
		for _, link := range links[mid] {
			arch := archetypeOf(link.LibraryID, link.Kind)
			weight := 1.0
			switch arch {
			case "category":
				weight = 2.0
			case "person":
				weight = 1.5
			}
			counts[link.EntityID] += weight
			if link.Title != "" {
				titles[link.EntityID] = link.Title
			}
		}
	}
	topEntities := strongestStationEntities(counts, stationNeighborhoodEntities)
	if len(topEntities) > 0 {
		idx := int(rankSeed % uint64(len(topEntities))) // #nosec G115 -- modulo len(topEntities) <= stationNeighborhoodEntities
		chosen := topEntities[idx]
		pool.seedEntity = chosen
		pool.neighborhoodTitle = titles[chosen]
		items, err := h.stationEntityMedia(ctx, scope, filter, chosen, func(it store.SourceItem) bool {
			return !queued[it.ID] && rules.admitsFields(it.Year, it.DurationSeconds)
		})
		if err == nil && len(items) > 0 {
			seedIDs := make([]store.MediaID, 0, len(items))
			for _, it := range items {
				seedIDs = append(seedIDs, it.ID)
			}
			return h.populateStationPoolFromSeedIDs(ctx, scope, filter, pool, seedIDs, rules, queued, rankSeed)
		}
	}
	return h.populateStationPoolFromSeedIDs(ctx, scope, filter, pool, catalogIDs, rules, queued, rankSeed)
}

// stationLibraryMediaIDs samples visible, unsealed audio Media across the
// allowed music libraries using already-reveal-filtered LibraryItems reads.
func (h *Handler) stationLibraryMediaIDs(ctx context.Context, filter store.LibraryFilter, limit int, rankSeed uint64) ([]store.MediaID, error) {
	if len(filter.AllowedIDs) == 0 || limit <= 0 {
		return nil, nil
	}
	perLib := max(limit/len(filter.AllowedIDs), 50)
	var all []store.MediaID
	for _, libID := range filter.AllowedIDs {
		items, err := h.readSourceItems(ctx, filter, store.SourceQuery{
			Kind:          "all-items",
			LibraryID:     libID,
			Limit:         perLib,
			Offset:        0,
			ExcludeExtras: true,
		})
		if err != nil {
			continue
		}
		for _, it := range items {
			if it.Kind == "media" {
				all = append(all, it.ID)
			}
		}
	}
	all = dedupeMediaIDs(all)
	return sampleStationIDs(all, limit, rankSeed), nil
}

func dedupeMediaIDs(ids []store.MediaID) []store.MediaID {
	if len(ids) <= 1 {
		return ids
	}
	seen := make(map[store.MediaID]bool, len(ids))
	out := make([]store.MediaID, 0, len(ids))
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (r stationReason) withFallbackPreset(pool stationPool, m store.Media) stationReason {
	if pool.presetKind == "" {
		return r
	}
	switch pool.presetKind {
	case stationPresetForgottenFavorites:
		if pool.presetPriority[m.ID] > 0 && r.key == l10n.StationReasonPlayed || r.key == l10n.StationReasonPicked {
			return stationReason{key: l10n.StationReasonForgotten}
		}
	case stationPresetHeavyRotation:
		if pool.presetPriority[m.ID] > 0 && (r.key == l10n.StationReasonPlayed || r.key == l10n.StationReasonPicked) {
			return stationReason{key: l10n.StationReasonHeavy}
		}
	case stationPresetDeepCuts:
		if pool.presetPriority[m.ID] > 0 && r.key == l10n.StationReasonPicked {
			return stationReason{key: l10n.StationReasonDiscovery}
		}
	case stationPresetTimeOfDay:
		if r.key == l10n.StationReasonPicked || r.key == l10n.StationReasonPlayed {
			return stationReason{key: l10n.StationReasonVibe}
		}
	case stationPresetLibraryNeighborhood:
		if pool.neighborhoodTitle != "" && (r.key == l10n.StationReasonFrom || r.key == l10n.StationReasonPicked) {
			return stationReason{key: l10n.StationReasonNeighborhood, args: l10n.Args{"title": pool.neighborhoodTitle}}
		}
	}
	return r
}
