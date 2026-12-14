package graph

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// Stations (ADR-0098 area 5). A "Station" is Beamfall Music PRODUCT LANGUAGE
// over a generated Play Queue — it is NEVER a Core schema type (invariant
// #1/#2). This file is the whole Station generator: it lives at the GRAPH layer
// (not the store) because materialization must subtract Sealed Library IDs
// before candidate collection, and Sealed/Unsealed state is obtained through
// app/graph composition via the libEncrypt seam (ADR-0098 §Stations,
// graph_libencrypt.go) — the store has no view of Sealed state. The generator
// composes existing, already-reveal-filtered store reads; it adds no schema.
//
// Order of operations is load-bearing: subtract Sealed Library IDs
// FIRST, then collect candidates, then apply hard Source filters, then rank,
// then materialize / explain. A Sealed (or hidden / restricted-unrevealed /
// non-music) Library's Media must never reach candidates, the window, or an
// explanation.

// stationWindowSize is the default rolling-window size materialized into the
// Play Queue. Stations conceptually generate an endless queue; the server
// materializes a bounded rolling window (ADR-0098 §Stations).
const stationWindowSize = 50

// stationMaxExtraSeeds bounds how many extra seeds can be blended with the primary seed.
const stationMaxExtraSeeds = 3

// stationSeedKinds is the closed set of seed kinds (ADR-0098 §Stations: Track,
// Artist, Album, Genre, or Collection). Track is a Media id; Artist/Album/Genre
// are Music Plugin Entity ids; Collection is a Collection id. The names are
// generic shape labels, not domain types. "media" and "entity" are the generic
// spellings of a Media and an Entity seed, so a client never has to name a
// plugin's Entity kind (CORE-2772). "sonic" (CORE-3074) is a Media id whose
// Station is the Media that sound most like it, in similarity order.
// "preset" resolves one of the zero-setup Auto-Curated Smart Stations.
var stationSeedKinds = map[string]bool{
	"track": true, "artist": true, "album": true, "genre": true, "collection": true,
	"media": true, "entity": true, "sonic": true, "preset": true,
}

// stationSonicPool is how many similar Media a sonic seed reads before the
// hard filter and the window apply.
const stationSonicPool = store.MaxSimilarMediaLimit

// stationSeed is the parsed seed for a generation request.
type stationSeed struct {
	kind string
	id   string
}

// stationSeedRef is a JSON-encoded seed reference for extraSeeds and destinationSeed.
type stationSeedRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// StationCandidate is the wire shape for one generated Station item. It is a
// Station-specific type, deliberately NOT the shared SourceItem (whose wire
// shape is pinned by TestNestedSchemaSourceItemShape) — it carries an
// Explanation, which SourceItem does not and must not. The Explanation is a
// product-safe string: it never reveals another Profile's behavior, a hidden /
// Sealed / restricted Library name, provider secrets, or a raw score vector
// (ADR-0098 §Stations).
type StationCandidate struct {
	MediaID     string `json:"mediaID"`
	LibraryID   string `json:"libraryID,omitempty"`
	Title       string `json:"title"`
	Explanation string `json:"explanation,omitempty"`
}

// StationGenerateResult is the read-only generation preview returned by
// stationGenerate: the rolling window of candidates plus a Station-level
// explanation (e.g. the scarcity note when few candidates survived filtering).
type StationGenerateResult struct {
	Candidates  []StationCandidate `json:"candidates"`
	Explanation string             `json:"explanation,omitempty"`
}

// generateStation runs the generator: subtract Sealed/non-music Libraries, then
// collect -> hard-filter -> rank/sequence -> window. It is the single code path
// both stationGenerate (preview) and stationStart (materialize) consume, so a
// previewed window and a started window are produced identically.
func (h *Handler) generateStation(ctx context.Context, scope auth.Scope, seed stationSeed, rules stationRules, tuning stationTuning, rankSeed uint64) ([]StationCandidate, string, error) {
	return h.generateStationAt(ctx, scope, seed, rules, tuning, rankSeed, time.Now().UTC())
}

func (h *Handler) generateStationAt(ctx context.Context, scope auth.Scope, seed stationSeed, rules stationRules, tuning stationTuning, rankSeed uint64, now time.Time) ([]StationCandidate, string, error) {
	locale := l10n.FromContext(ctx)
	// 1. Sealed + non-music subtraction FIRST: build a filter scoped
	//    to the caller's visible, music-plugin, NON-Sealed Libraries only.
	filter, err := h.sealedFreeStationFilter(ctx, scope)
	if err != nil {
		return nil, "", err
	}
	if rules.LibraryID != "" {
		targetLib := store.LibraryID(strings.TrimSpace(rules.LibraryID))
		if !slices.Contains(filter.AllowedIDs, targetLib) {
			return []StationCandidate{}, stationScarcityExplanation(locale, 0), nil
		}
		filter.AllowedIDs = []store.LibraryID{targetLib}
	}
	if len(filter.AllowedIDs) == 0 {
		// No music Library is currently both visible and unsealed — the Station
		// has no candidate space. Empty window, scarcity explanation; reveals no
		// Library name.
		return []StationCandidate{}, stationScarcityExplanation(locale, 0), nil
	}

	// 2. Collect candidates for the seed (plus up to 3 extraSeeds and optional
	//    destinationSeed for Sonic Adventure) through reveal-filtered store reads,
	//    each constrained to the sealed-free music filter.
	queued, err := h.stationQueued(ctx, scope, filter, rules)
	if err != nil {
		return nil, "", err
	}
	for _, id := range rules.ExcludeMediaIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			queued[store.MediaID(trimmed)] = true
		}
	}
	pool, destMediaIDs, err := h.collectStationPool(ctx, scope, filter, seed, rules, tuning, queued, rankSeed, now)
	if err != nil {
		return nil, "", err
	}

	// 3. Hard Source filters BEFORE ranking. rules.admits is the hard
	//    predicate: an item it rejects is removed from the candidate set here, so
	//    it can never appear in the window or an explanation.
	candidates := make([]store.Media, 0, len(pool.candidates))
	for _, m := range pool.candidates {
		if !queued[m.ID] && rules.admits(m, pool.links[m.ID]) {
			candidates = append(candidates, m)
		}
	}

	// 4. Score & sequence: deterministic given rankSeed. Tuning is
	//    RANKING-ONLY — it reorders the post-filter set and can never admit an
	//    item rules.admits already rejected.
	played := h.stationPlayed(ctx, scope, filter, candidates)
	scored := scoreStationCandidates(pool, candidates, played, rankSeed)
	if pool.seed.kind == "sonic" && !tuning.hasExtendedDJ() {
		rankStationCandidates(scored, tuning)
	} else {
		sig := h.loadStationSignals(ctx, scope, filter, pool, candidates, tuning, destMediaIDs, now)
		applyStationDJTuning(scored, pool, sig, tuning)
		scored = orderStationCandidates(scored, pool, sig, tuning, rankSeed)
	}

	// 5. Rolling window.
	if len(scored) > stationWindowSize {
		scored = scored[:stationWindowSize]
	}
	out := make([]StationCandidate, len(scored))
	for i, c := range scored {
		reason := c.reason.withFallbackPreset(pool, c.item)
		out[i] = StationCandidate{
			MediaID:     string(c.item.ID),
			LibraryID:   string(c.item.LibraryID),
			Title:       c.item.Title,
			Explanation: reason.text(locale),
		}
	}
	return out, stationScarcityExplanation(locale, len(out)), nil
}

// stationQueued returns the Media in the acting Profile's Play Queue when the
// rules exclude them, and nothing otherwise.
func (h *Handler) stationQueued(ctx context.Context, scope auth.Scope, filter store.LibraryFilter, rules stationRules) (map[store.MediaID]bool, error) {
	queued := map[store.MediaID]bool{}
	if !rules.ExcludeQueued {
		return queued, nil
	}
	q, err := h.store.PlayQueue(ctx, scope.ProfileID, filter)
	if err != nil {
		return nil, err
	}
	for _, entry := range q.Entries {
		queued[entry.Item.ID] = true
	}
	return queued, nil
}

// sealedFreeStationFilter returns a LibraryFilter restricted to the caller's
// visible Libraries that are (a) bound to a station-capable plugin and (b) NOT Sealed.
// This single chokepoint enforces three ADR-0098 constraints at once: Stations
// never cross ineligible Libraries; Sealed Library IDs are subtracted before
// candidate collection; and hidden / restricted-unrevealed Libraries are already
// excluded because the enumeration runs through scope.LibraryFilter().
func (h *Handler) sealedFreeStationFilter(ctx context.Context, scope auth.Scope) (store.LibraryFilter, error) {
	libraries, err := h.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return store.LibraryFilter{}, err
	}
	eligible := map[string]bool{}
	for _, id := range h.plugins.FeatureEligiblePluginIDs(plugin.FeatureAudioStation) {
		eligible[string(id)] = true
	}
	allowed := make([]store.LibraryID, 0, len(libraries))
	for _, lib := range libraries {
		if lib.PluginID == nil || !eligible[*lib.PluginID] {
			continue
		}
		if h.librarySealed(lib.ID) {
			continue
		}
		allowed = append(allowed, lib.ID)
	}
	return store.LibraryFilter{
		AllowedIDs:      allowed,
		AllLibraries:    false,
		Revealed:        scope.Revealed,
		Certification:   scope.Certification,
		GrantedMediaIDs: scope.GrantedMediaIDs,
		PlaybackGate:    true,
		ViewerProfileID: scope.ProfileID,
		SharedScreen:    scope.IsPlayerBound() || scope.AmbientPosture,
		PersonalScreen:  scope.AmbientPosture && !scope.IsPlayerBound(),
	}, nil
}

// Similarity bounds (CORE-2772).
const (
	stationSeedMediaCap     = 200
	stationExpandEntities   = 12
	stationPerEntityCap     = 100
	stationEntityReadPage   = 200
	stationEntityReadCap    = 2000
	stationEntityScanCap    = 50000
	stationSeedEntityWeight = 10
)

// stationPool is the collected candidate space plus the seed profile the
// ranker scores it against.
type stationPool struct {
	seed              stationSeed
	seedMedia         map[store.MediaID]bool
	seedEntity        store.EntityID
	profile           map[store.EntityID]float64
	archetypes        map[store.EntityID]string
	seedYear          int
	candidates        []store.Media
	links             map[store.MediaID][]store.MediaEntityLink
	presetKind        string
	presetSlot        string
	presetPriority    map[store.MediaID]float64
	neighborhoodTitle string
}

func newStationPool(seed stationSeed) stationPool {
	return stationPool{
		seed:           seed,
		seedMedia:      map[store.MediaID]bool{},
		profile:        map[store.EntityID]float64{},
		archetypes:     map[store.EntityID]string{},
		presetPriority: map[store.MediaID]float64{},
	}
}

func (h *Handler) collectStationPool(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	seed stationSeed,
	rules stationRules,
	tuning stationTuning,
	queued map[store.MediaID]bool,
	rankSeed uint64,
	now time.Time,
) (stationPool, []store.MediaID, error) {
	if seed.kind == "preset" {
		pool, err := h.collectPresetStationCandidates(ctx, scope, filter, seed, rules, tuning, queued, rankSeed, now)
		if err != nil {
			return pool, nil, err
		}
		return h.mergeSupplementalSeeds(ctx, scope, filter, pool, rules, tuning, queued, rankSeed)
	}
	pool, err := h.collectStationCandidates(ctx, scope, filter, seed, rules, queued, rankSeed)
	if err != nil {
		return pool, nil, err
	}
	return h.mergeSupplementalSeeds(ctx, scope, filter, pool, rules, tuning, queued, rankSeed)
}

func (h *Handler) mergeSupplementalSeeds(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	pool stationPool,
	rules stationRules,
	tuning stationTuning,
	queued map[store.MediaID]bool,
	rankSeed uint64,
) (stationPool, []store.MediaID, error) {
	var extraIDs []store.MediaID
	extraCount := 0
	for _, ref := range tuning.ExtraSeeds {
		if extraCount >= stationMaxExtraSeeds {
			break
		}
		parsed := stationSeed{
			kind: strings.ToLower(strings.TrimSpace(ref.Kind)),
			id:   strings.TrimSpace(ref.ID),
		}
		if parsed.kind == "" || parsed.id == "" || !stationSeedKinds[parsed.kind] || parsed.kind == "preset" {
			continue
		}
		if parsed.kind == pool.seed.kind && parsed.id == pool.seed.id {
			continue
		}
		seedMedia, seedEntity, err := h.resolveSeedMediaIDs(ctx, scope, filter, parsed)
		if err != nil || len(seedMedia) == 0 {
			continue
		}
		extraCount++
		if seedEntity != "" {
			pool.profile[seedEntity] += stationSeedEntityWeight * 0.75
		}
		seedMedia = sampleStationIDs(seedMedia, stationSeedMediaCap/2, rankSeed^uint64(extraCount))
		extraIDs = append(extraIDs, seedMedia...)
	}

	var destMediaIDs []store.MediaID
	if tuning.DestinationSeed != nil {
		dest := stationSeed{
			kind: strings.ToLower(strings.TrimSpace(tuning.DestinationSeed.Kind)),
			id:   strings.TrimSpace(tuning.DestinationSeed.ID),
		}
		if dest.kind != "" && dest.id != "" && stationSeedKinds[dest.kind] && dest.kind != "preset" {
			ids, destEnt, err := h.resolveSeedMediaIDs(ctx, scope, filter, dest)
			if err == nil && len(ids) > 0 {
				destMediaIDs = sampleStationIDs(ids, 20, rankSeed^0x55aa)
				extraIDs = append(extraIDs, destMediaIDs...)
				if destEnt != "" {
					if items, err := h.stationEntityMedia(ctx, scope, filter, destEnt, func(it store.SourceItem) bool {
						return !queued[it.ID] && rules.admitsFields(it.Year, it.DurationSeconds)
					}); err == nil {
						for i, it := range items {
							if i >= stationPerEntityCap/2 {
								break
							}
							extraIDs = append(extraIDs, it.ID)
						}
					}
				}
			}
		}
	}

	if len(extraIDs) == 0 && (!tuning.hasExtendedDJ() || pool.seed.kind != "sonic") {
		return pool, destMediaIDs, nil
	}

	// Blend sonic neighbors from all active seeds + destination for smooth bridges.
	var sonicSeeds []store.MediaID
	for id := range pool.seedMedia {
		sonicSeeds = append(sonicSeeds, id)
	}
	sonicSeeds = append(sonicSeeds, extraIDs...)
	if len(sonicSeeds) > 0 && len(sonicSeeds) <= store.MaxSimilarMediaSeeds {
		if similar, err := h.store.SimilarMedia(ctx, filter, store.SonicEmbeddingKind, sonicSeeds, stationSonicPool); err == nil {
			for _, r := range similar {
				extraIDs = append(extraIDs, r.MediaID)
			}
		}
	}

	// Expand entity neighbors for extra seeds as well.
	if len(extraIDs) > 0 {
		extraLinks, err := h.store.MediaEntityLinks(ctx, extraIDs)
		if err == nil {
			archetypeOf := h.stationArchetypeLookup(ctx)
			extraProfile := map[store.EntityID]float64{}
			for _, id := range extraIDs {
				for _, link := range extraLinks[id] {
					arch := archetypeOf(link.LibraryID, link.Kind)
					pool.archetypes[link.EntityID] = arch
					w := stationArchetypeWeight(arch)
					extraProfile[link.EntityID] += w
					pool.profile[link.EntityID] += w * 0.75
				}
			}
			for _, entID := range strongestStationEntities(extraProfile, 6) {
				items, err := h.stationEntityMedia(ctx, scope, filter, entID, func(it store.SourceItem) bool {
					return !queued[it.ID] && rules.admitsFields(it.Year, it.DurationSeconds)
				})
				if err != nil {
					continue
				}
				rel := make([]store.MediaID, 0, len(items))
				for _, it := range items {
					rel = append(rel, it.ID)
				}
				extraIDs = append(extraIDs, sampleStationIDs(rel, stationPerEntityCap/2, rankSeed)...)
			}
		}
	}

	if len(extraIDs) == 0 {
		return pool, destMediaIDs, nil
	}
	visible, err := h.store.MediaByIDs(ctx, extraIDs, filter)
	if err != nil {
		return pool, destMediaIDs, err
	}
	seen := make(map[store.MediaID]bool, len(pool.candidates)+len(extraIDs))
	for _, m := range pool.candidates {
		seen[m.ID] = true
	}
	var added []store.MediaID
	for _, id := range extraIDs {
		if seen[id] {
			continue
		}
		if m, ok := visible[id]; ok {
			seen[id] = true
			pool.candidates = append(pool.candidates, m)
			added = append(added, id)
		}
	}
	if len(added) > 0 {
		if moreLinks, err := h.store.MediaEntityLinks(ctx, added); err == nil {
			if pool.links == nil {
				pool.links = map[store.MediaID][]store.MediaEntityLink{}
			}
			archetypeOf := h.stationArchetypeLookup(ctx)
			for id, links := range moreLinks {
				pool.links[id] = links
				for _, link := range links {
					if _, ok := pool.archetypes[link.EntityID]; !ok {
						pool.archetypes[link.EntityID] = archetypeOf(link.LibraryID, link.Kind)
					}
				}
			}
		}
	}
	return pool, destMediaIDs, nil
}

func (h *Handler) resolveSeedMediaIDs(ctx context.Context, scope auth.Scope, filter store.LibraryFilter, seed stationSeed) ([]store.MediaID, store.EntityID, error) {
	var seedIDs []store.MediaID
	switch seed.kind {
	case "track", "media", "sonic":
		media, err := h.store.Media(ctx, store.MediaID(seed.id), filter)
		if err != nil {
			return nil, "", clientError("unknown station seed")
		}
		seedIDs = append(seedIDs, media.ID)
		return seedIDs, "", nil
	case "artist", "album", "genre", "entity":
		items, err := h.stationEntityMedia(ctx, scope, filter, store.EntityID(seed.id), nil)
		if err != nil {
			return nil, "", clientError("unknown station seed")
		}
		for _, it := range items {
			seedIDs = append(seedIDs, it.ID)
		}
		return seedIDs, store.EntityID(seed.id), nil
	case "collection":
		members, err := h.store.ResolveCollectionMembers(ctx, store.CollectionID(seed.id), filter)
		if err != nil {
			return nil, "", clientError("unknown station seed")
		}
		for _, m := range members {
			seedIDs = append(seedIDs, m.MediaID)
		}
		return seedIDs, "", nil
	default:
		return nil, "", clientError("seedKind must be one of media, entity, collection, track, artist, album, genre, sonic, preset")
	}
}

// collectStationCandidates gathers candidate Media for a primary seed.
func (h *Handler) collectStationCandidates(ctx context.Context, scope auth.Scope, filter store.LibraryFilter, seed stationSeed, rules stationRules, queued map[store.MediaID]bool, rankSeed uint64) (stationPool, error) {
	pool := newStationPool(seed)
	if seed.kind == "sonic" {
		return h.collectSonicStationCandidates(ctx, filter, pool)
	}
	seedIDs, seedEntity, err := h.resolveSeedMediaIDs(ctx, scope, filter, seed)
	if err != nil {
		return pool, err
	}
	pool.seedEntity = seedEntity
	// A large seed samples from what is not queued yet, so top-ups reach the
	// members an earlier sample left out.
	if unqueued := slices.DeleteFunc(slices.Clone(seedIDs), func(id store.MediaID) bool { return queued[id] }); len(unqueued) > 0 {
		seedIDs = unqueued
	}
	seedIDs = sampleStationIDs(seedIDs, stationSeedMediaCap, rankSeed)
	return h.populateStationPoolFromSeedIDs(ctx, scope, filter, pool, seedIDs, rules, queued, rankSeed)
}

func (h *Handler) populateStationPoolFromSeedIDs(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	pool stationPool,
	seedIDs []store.MediaID,
	rules stationRules,
	queued map[store.MediaID]bool,
	rankSeed uint64,
) (stationPool, error) {
	seedRows, err := h.store.MediaByIDs(ctx, seedIDs, filter)
	if err != nil {
		return pool, err
	}
	visibleSeed := make([]store.MediaID, 0, len(seedIDs))
	var years []int
	for _, id := range seedIDs {
		m, ok := seedRows[id]
		if !ok || pool.seedMedia[id] {
			continue
		}
		pool.seedMedia[id] = true
		visibleSeed = append(visibleSeed, id)
		if m.Year > 0 {
			years = append(years, m.Year)
		}
	}
	if len(years) > 0 {
		sort.Ints(years)
		pool.seedYear = years[len(years)/2]
	}
	seedLinks, err := h.store.MediaEntityLinks(ctx, visibleSeed)
	if err != nil {
		return pool, err
	}
	archetypeOf := h.stationArchetypeLookup(ctx)
	for _, id := range visibleSeed {
		for _, link := range seedLinks[id] {
			archetype := archetypeOf(link.LibraryID, link.Kind)
			pool.archetypes[link.EntityID] = archetype
			pool.profile[link.EntityID] += stationArchetypeWeight(archetype)
		}
	}
	if pool.seedEntity != "" {
		pool.profile[pool.seedEntity] += stationSeedEntityWeight
	}

	expand := strongestStationEntities(pool.profile, stationExpandEntities)
	if len(rules.AnyEntityIDs) > 0 {
		expand = expand[:0]
		for _, id := range rules.AnyEntityIDs {
			expand = append(expand, store.EntityID(id))
		}
	}
	ids := append([]store.MediaID{}, visibleSeed...)
	expanded := map[store.EntityID]bool{}
	for _, entityID := range expand {
		if expanded[entityID] {
			continue
		}
		expanded[entityID] = true
		items, err := h.stationEntityMedia(ctx, scope, filter, entityID, func(it store.SourceItem) bool {
			return !queued[it.ID] && rules.admitsFields(it.Year, it.DurationSeconds)
		})
		if err != nil {
			continue
		}
		related := make([]store.MediaID, 0, len(items))
		for _, it := range items {
			related = append(related, it.ID)
		}
		ids = append(ids, sampleStationIDs(related, stationPerEntityCap, rankSeed)...)
	}

	visible, err := h.store.MediaByIDs(ctx, ids, filter)
	if err != nil {
		return pool, err
	}
	seen := make(map[store.MediaID]bool, len(ids))
	pool.candidates = make([]store.Media, 0, len(ids))
	kept := make([]store.MediaID, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if m, ok := visible[id]; ok {
			pool.candidates = append(pool.candidates, m)
			kept = append(kept, id)
		}
	}
	pool.links, err = h.store.MediaEntityLinks(ctx, kept)
	if err != nil {
		return pool, err
	}
	for _, links := range pool.links {
		for _, link := range links {
			if _, ok := pool.archetypes[link.EntityID]; !ok {
				pool.archetypes[link.EntityID] = archetypeOf(link.LibraryID, link.Kind)
			}
		}
	}
	return pool, nil
}

// collectSonicStationCandidates pools a sonic seed (CORE-3074): the seed, then
// the Media that sound most like it, nearest first, each resolved through the
// sealed-free music filter. A seed with no vector pools just itself.
func (h *Handler) collectSonicStationCandidates(ctx context.Context, filter store.LibraryFilter, pool stationPool) (stationPool, error) {
	media, err := h.store.Media(ctx, store.MediaID(pool.seed.id), filter)
	if err != nil {
		return pool, clientError("unknown station seed")
	}
	pool.seedMedia[media.ID] = true
	ids := []store.MediaID{media.ID}
	similar, err := h.store.SimilarMedia(ctx, filter, store.SonicEmbeddingKind, []store.MediaID{media.ID}, stationSonicPool)
	if err != nil {
		return pool, err
	}
	for _, r := range similar {
		ids = append(ids, r.MediaID)
	}
	visible, err := h.store.MediaByIDs(ctx, ids, filter)
	if err != nil {
		return pool, err
	}
	kept := make([]store.MediaID, 0, len(ids))
	for _, id := range ids {
		if m, ok := visible[id]; ok && !slices.Contains(kept, id) {
			pool.candidates = append(pool.candidates, m)
			kept = append(kept, id)
		}
	}
	pool.links, err = h.store.MediaEntityLinks(ctx, kept)
	return pool, err
}

// stationEntityMedia reads an Entity's Media through the entity-media Source.
func (h *Handler) stationEntityMedia(ctx context.Context, scope auth.Scope, filter store.LibraryFilter, entityID store.EntityID, keep func(store.SourceItem) bool) ([]store.SourceItem, error) {
	var out []store.SourceItem
	for offset := 0; len(out) < stationEntityReadCap && offset < stationEntityScanCap; offset += stationEntityReadPage {
		page, err := h.readSourceItems(ctx, filter, store.SourceQuery{
			Kind:          "entity-media",
			EntityID:      entityID,
			Limit:         stationEntityReadPage,
			Offset:        offset,
			ProfileID:     scope.ProfileID,
			ExcludeExtras: true,
		})
		if err != nil {
			return nil, err
		}
		for _, it := range page {
			if keep == nil || keep(it) {
				out = append(out, it)
			}
		}
		if len(page) < stationEntityReadPage {
			break
		}
	}
	return out, nil
}

// stationArchetypeLookup maps an Entity kind to its plugin-declared archetype.
func (h *Handler) stationArchetypeLookup(ctx context.Context) func(store.LibraryID, string) string {
	byLibrary := map[store.LibraryID]map[string]string{}
	return func(libraryID store.LibraryID, kind string) string {
		kinds, ok := byLibrary[libraryID]
		if !ok {
			kinds = map[string]string{}
			if bundle, found := h.libraryBundle(ctx, libraryID); found {
				for _, k := range bundle.EntityKinds {
					kinds[k.Name] = k.Archetype
				}
			}
			byLibrary[libraryID] = kinds
		}
		return kinds[kind]
	}
}

func stationArchetypeWeight(archetype string) float64 {
	switch archetype {
	case "person":
		return 3
	case "container":
		return 2
	case "category":
		return 1.5
	}
	return 1
}

func strongestStationEntities(profile map[store.EntityID]float64, n int) []store.EntityID {
	ids := make([]store.EntityID, 0, len(profile))
	for id := range profile {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if profile[ids[i]] != profile[ids[j]] {
			return profile[ids[i]] > profile[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if len(ids) > n {
		ids = ids[:n]
	}
	return ids
}

func sampleStationIDs(ids []store.MediaID, n int, rankSeed uint64) []store.MediaID {
	if len(ids) <= n {
		return ids
	}
	sampled := append([]store.MediaID{}, ids...)
	sort.SliceStable(sampled, func(i, j int) bool {
		return stationRankKey(sampled[i], rankSeed) < stationRankKey(sampled[j], rankSeed)
	})
	return sampled[:n]
}

func (h *Handler) stationPlayed(ctx context.Context, scope auth.Scope, filter store.LibraryFilter, candidates []store.Media) map[store.MediaID]bool {
	played := map[store.MediaID]bool{}
	if len(candidates) == 0 {
		return played
	}
	items := make([]store.SourceItem, len(candidates))
	for i, m := range candidates {
		items[i] = store.SourceItem{ID: m.ID, Kind: "media"}
	}
	if err := h.store.AnnotateEngagement(ctx, scope.ProfileID, filter, items, nil); err != nil {
		return played
	}
	for _, it := range items {
		if it.Engagement != nil && it.Engagement.Completed {
			played[it.ID] = true
		}
	}
	return played
}

type stationScored struct {
	item   store.Media
	lead   bool
	score  float64
	key    uint64
	reason stationReason
}

func scoreStationCandidates(pool stationPool, candidates []store.Media, played map[store.MediaID]bool, rankSeed uint64) []stationScored {
	out := make([]stationScored, len(candidates))
	if pool.seed.kind == "sonic" {
		for i, m := range candidates {
			out[i] = stationScored{
				item:   m,
				lead:   pool.seedMedia[m.ID],
				score:  -float64(i),
				key:    stationRankKey(m.ID, rankSeed),
				reason: stationReason{key: l10n.StationReasonSonic},
			}
		}
		return out
	}
	for i, m := range candidates {
		key := stationRankKey(m.ID, rankSeed)
		c := stationScored{item: m, key: key, score: float64(key%1000) / 1000 * 1.5}
		var best store.MediaEntityLink
		bestWeight := 0.0
		for _, link := range pool.links[m.ID] {
			if _, shared := pool.profile[link.EntityID]; !shared {
				continue
			}
			weight := stationArchetypeWeight(pool.archetypes[link.EntityID])
			if link.EntityID == pool.seedEntity {
				weight += 3
			}
			c.score += weight
			if weight > bestWeight {
				best, bestWeight = link, weight
			}
		}
		era := 0
		if pool.seedYear > 0 && m.Year > 0 {
			switch gap := abs(m.Year - pool.seedYear); {
			case gap <= 5:
				era = 2
			case gap <= 10:
				era = 1
			}
		}
		c.score += float64(era)
		if played[m.ID] {
			c.score++
		}
		switch {
		case pool.seedMedia[m.ID] && (pool.seed.kind == "track" || pool.seed.kind == "media"):
			c.lead = true
			c.reason = stationReason{key: l10n.StationReasonSeed}
		case pool.seedMedia[m.ID] && pool.seed.kind == "collection":
			c.reason = stationReason{key: l10n.StationReasonSeed}
		case bestWeight > 0 && best.EntityID == pool.seedEntity:
			c.reason = stationReason{key: l10n.StationReasonFrom, args: l10n.Args{"title": best.Title}}
		case bestWeight > 0 && pool.archetypes[best.EntityID] == "category":
			c.reason = stationReason{key: l10n.StationReasonCategory, args: l10n.Args{"title": best.Title}}
		case bestWeight > 0:
			c.reason = stationReason{key: l10n.StationReasonShared, args: l10n.Args{"title": best.Title}}
		case era > 0:
			c.reason = stationReason{key: l10n.StationReasonEra, args: l10n.Args{"decade": strconv.Itoa(pool.seedYear / 10 * 10)}}
		case played[m.ID]:
			c.reason = stationReason{key: l10n.StationReasonPlayed}
		default:
			c.reason = stationReason{key: l10n.StationReasonPicked}
		}
		out[i] = c
	}
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

type stationReason struct {
	key  l10n.Key
	args l10n.Args
}

func (r stationReason) text(locale string) string { return l10n.Text(locale, r.key, r.args) }

func rankStationCandidates(candidates []stationScored, tuning stationTuning) {
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.lead != b.lead {
			return a.lead
		}
		if ba, bb := tuning.bias(a.item), tuning.bias(b.item); ba != bb {
			return ba > bb
		}
		if a.score != b.score {
			return a.score > b.score
		}
		return a.key < b.key
	})
}

func stationRankKey(id store.MediaID, rankSeed uint64) uint64 {
	hsh := fnv.New64a()
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], rankSeed)
	_, _ = hsh.Write(buf[:])
	_, _ = hsh.Write([]byte(id))
	return hsh.Sum64()
}

// stationRules is the parsed, EXECUTING hard Source filter (ADR-0098: hard
// filters apply before ranking).
type stationRules struct {
	MinYear            int      `json:"minYear"`
	MaxYear            int      `json:"maxYear"`
	MinDurationSeconds int      `json:"minDurationSeconds"`
	MaxDurationSeconds int      `json:"maxDurationSeconds"`
	Decades            []int    `json:"decades"`
	AnyEntityIDs       []string `json:"anyEntityIDs"`
	LibraryID          string   `json:"libraryID,omitempty"`
	ExcludeMediaIDs    []string `json:"excludeMediaIDs,omitempty"`
	// ExcludeQueued drops Media already in the acting Profile's Play Queue, so
	// a top-up reaches past what the Station already queued.
	ExcludeQueued bool `json:"excludeQueued"`
}

func (r stationRules) admits(m store.Media, links []store.MediaEntityLink) bool {
	if len(r.AnyEntityIDs) > 0 && !slices.ContainsFunc(links, func(link store.MediaEntityLink) bool {
		return slices.Contains(r.AnyEntityIDs, string(link.EntityID))
	}) {
		return false
	}
	return r.admitsFields(m.Year, m.DurationSeconds)
}

func (r stationRules) admitsFields(year, durationSeconds int) bool {
	if len(r.Decades) > 0 && (year == 0 || !slices.Contains(r.Decades, year/10*10)) {
		return false
	}
	if r.MinYear > 0 && (year == 0 || year < r.MinYear) {
		return false
	}
	if r.MaxYear > 0 && year > r.MaxYear {
		return false
	}
	if r.MinDurationSeconds > 0 && durationSeconds < r.MinDurationSeconds {
		return false
	}
	if r.MaxDurationSeconds > 0 && durationSeconds > r.MaxDurationSeconds {
		return false
	}
	return true
}

// stationTuning is the parsed, EXECUTING ranking hint set. Tuning is
// ranking-only: it reorders the post-filter candidate set and never includes or
// excludes an item.
type stationTuning struct {
	PreferRecent      bool             `json:"preferRecent,omitempty"`
	Familiarity       string           `json:"familiarity,omitempty"`
	Energy            string           `json:"energy,omitempty"`
	Spread            string           `json:"spread,omitempty"`
	ExtraSeeds        []stationSeedRef `json:"extraSeeds,omitempty"`
	DestinationSeed   *stationSeedRef  `json:"destinationSeed,omitempty"`
	GuestDJ           string           `json:"guestDJ,omitempty"`
	ShuffleMode       string           `json:"shuffleMode,omitempty"`
	PreferMediaIDs    []string         `json:"preferMediaIDs,omitempty"`
	AvoidMediaIDs     []string         `json:"avoidMediaIDs,omitempty"`
	EarlySkipMediaIDs []string         `json:"earlySkipMediaIDs,omitempty"`
	SessionDepth      int              `json:"sessionDepth,omitempty"`
	HourOfDay         *int             `json:"hourOfDay,omitempty"`
}

func (t stationTuning) hasExtendedDJ() bool {
	return t.Familiarity != "" || t.Energy != "" || t.Spread != "" ||
		len(t.ExtraSeeds) > 0 || t.DestinationSeed != nil ||
		t.GuestDJ != "" || t.ShuffleMode != "" ||
		len(t.PreferMediaIDs) > 0 || len(t.AvoidMediaIDs) > 0 ||
		len(t.EarlySkipMediaIDs) > 0 || t.SessionDepth > 0 || t.HourOfDay != nil
}

func (t stationTuning) bias(m store.Media) int {
	if t.PreferRecent {
		return m.Year
	}
	return 0
}

func parseStationRules(raw string) (stationRules, error) {
	var r stationRules
	if strings.TrimSpace(raw) == "" {
		return r, nil
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return stationRules{}, clientError("rulesJSON is not valid JSON")
	}
	return r, nil
}

func parseStationTuning(raw string) (stationTuning, error) {
	var t stationTuning
	if strings.TrimSpace(raw) == "" {
		return t, nil
	}
	if err := json.Unmarshal([]byte(raw), &t); err != nil {
		return stationTuning{}, clientError("tuningJSON is not valid JSON")
	}
	return t, nil
}

func stationScarcityExplanation(locale string, n int) string {
	if n == 0 {
		return l10n.Text(locale, l10n.StationEmpty, nil)
	}
	if n < stationWindowSize {
		return l10n.Text(locale, l10n.StationShort, nil)
	}
	return ""
}

func stationRankSeedFor(req request) uint64 {
	if raw := strings.TrimSpace(trimmedVariable(req, "seed")); raw != "" {
		hsh := fnv.New64a()
		_, _ = hsh.Write([]byte(raw))
		return hsh.Sum64()
	}
	return uint64(time.Now().UnixNano())
}

func parseStationSeed(req request) (stationSeed, error) {
	kind := strings.ToLower(strings.TrimSpace(trimmedVariable(req, "seedKind")))
	id := strings.TrimSpace(trimmedVariable(req, "seedID"))
	if kind == "" || id == "" {
		return stationSeed{}, clientError("seedKind and seedID are required")
	}
	if !stationSeedKinds[kind] {
		return stationSeed{}, clientError("seedKind must be one of media, entity, collection, track, artist, album, genre, sonic, preset")
	}
	return stationSeed{kind: kind, id: id}, nil
}

func (h *Handler) stationGenerate(ctx context.Context, scope auth.Scope, req request) (StationGenerateResult, error) {
	seed, rules, tuning, err := parseStationRequest(req)
	if err != nil {
		return StationGenerateResult{}, err
	}
	candidates, explanation, err := h.generateStation(ctx, scope, seed, rules, tuning, stationRankSeedFor(req))
	if err != nil {
		return StationGenerateResult{}, err
	}
	return StationGenerateResult{Candidates: candidates, Explanation: explanation}, nil
}

func parseStationRequest(req request) (stationSeed, stationRules, stationTuning, error) {
	seed, err := parseStationSeed(req)
	if err != nil {
		return stationSeed{}, stationRules{}, stationTuning{}, err
	}
	rules, err := parseStationRules(stringVar(req, "rulesJSON"))
	if err != nil {
		return stationSeed{}, stationRules{}, stationTuning{}, err
	}
	tuning, err := parseStationTuning(stringVar(req, "tuningJSON"))
	if err != nil {
		return stationSeed{}, stationRules{}, stationTuning{}, err
	}
	return seed, rules, tuning, nil
}

func (h *Handler) stationStart(ctx context.Context, scope auth.Scope, req request) ([]SourceItem, error) {
	expected, err := checkExpectedProfile(scope, req)
	if err != nil {
		return nil, err
	}
	seed, rules, tuning, err := parseStationRequest(req)
	if err != nil {
		return nil, err
	}
	candidates, _, err := h.generateStation(ctx, scope, seed, rules, tuning, stationRankSeedFor(req))
	if err != nil {
		return nil, err
	}
	mediaIDs := make([]store.MediaID, len(candidates))
	for i, c := range candidates {
		mediaIDs[i] = store.MediaID(c.MediaID)
	}
	authorization, err := h.queueWriteAuthorization(ctx, scope, expected)
	if err != nil {
		return nil, err
	}
	committed, err := h.store.StartQueueStation(ctx, authorization, mediaIDs, boolVar(req, "confirmReplace"))
	if errors.Is(err, store.ErrQueueReplaceNeedsConfirm) {
		return nil, reasonedClientError{message: clientError("queue has items; pass confirmReplace to replace it"), reason: ErrorReasonQueueReplaceUnconfirmed}
	}
	if err != nil {
		return nil, queueWriteError(err)
	}
	return h.queueItems(ctx, committed)
}

// SavedStationInfo is the wire shape for one saved Station (ADR-0098 area 5).
type SavedStationInfo struct {
	ID         string `json:"id"`
	ProfileID  string `json:"profileID"`
	LibraryID  string `json:"libraryID"`
	Name       string `json:"name"`
	SeedJSON   string `json:"seedJSON"`
	RulesJSON  string `json:"rulesJSON"`
	TuningJSON string `json:"tuningJSON"`
	CreatedAt  string `json:"createdAt,omitempty"`
}

func savedStationInfo(st store.SavedStation) SavedStationInfo {
	return SavedStationInfo{
		ID:         string(st.ID),
		ProfileID:  string(st.ProfileID),
		LibraryID:  string(st.LibraryID),
		Name:       st.Name,
		SeedJSON:   st.SeedJSON,
		RulesJSON:  st.RulesJSON,
		TuningJSON: st.TuningJSON,
		CreatedAt:  formatOptionalTime(st.CreatedAt),
	}
}

func (h *Handler) stations(ctx context.Context, scope auth.Scope, req request) ([]SavedStationInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	if libraryID == "" {
		return nil, clientError("libraryID is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, clientError("unknown library")
	}
	stations, err := h.store.SavedStations(ctx, scope.ProfileID, store.LibraryID(libraryID))
	if err != nil {
		return nil, err
	}
	infos := make([]SavedStationInfo, len(stations))
	for i, st := range stations {
		infos[i] = savedStationInfo(st)
	}
	return infos, nil
}

func (h *Handler) stationSave(ctx context.Context, scope auth.Scope, req request) (SavedStationInfo, error) {
	libraryID := trimmedVariable(req, "libraryID")
	name := stringVar(req, "name")
	if libraryID == "" {
		return SavedStationInfo{}, clientError("libraryID is required")
	}
	if name == "" {
		return SavedStationInfo{}, clientError("name is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, store.LibraryID(libraryID))
	if err != nil {
		return SavedStationInfo{}, err
	}
	if !visible {
		return SavedStationInfo{}, clientError("unknown library")
	}
	st, err := h.store.CreateSavedStation(ctx, store.SavedStation{
		ProfileID:  scope.ProfileID,
		LibraryID:  store.LibraryID(libraryID),
		Name:       name,
		SeedJSON:   stringVar(req, "seedJSON"),
		RulesJSON:  stringVar(req, "rulesJSON"),
		TuningJSON: stringVar(req, "tuningJSON"),
	}, time.Now().UTC())
	if err != nil {
		return SavedStationInfo{}, err
	}
	return savedStationInfo(st), nil
}

func (h *Handler) stationDelete(ctx context.Context, scope auth.Scope, req request) (SavedStationInfo, error) {
	id := trimmedVariable(req, "id")
	if id == "" {
		return SavedStationInfo{}, clientError("id is required")
	}
	st, err := h.store.SavedStationByID(ctx, store.SavedStationID(id))
	if err != nil || st.ProfileID != scope.ProfileID {
		return SavedStationInfo{}, clientError("unknown saved station")
	}
	removed, err := h.store.DeleteSavedStation(ctx, store.SavedStationID(id))
	if err != nil {
		return SavedStationInfo{}, clientError("unknown saved station")
	}
	if err := h.logActivity(ctx, scope, store.ActivitySavedStationDelete, "saved_station", string(removed.ID), removed.LibraryID); err != nil {
		return SavedStationInfo{}, err
	}
	return savedStationInfo(removed), nil
}
