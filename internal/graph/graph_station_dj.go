package graph

import (
	"context"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/store"
)

const (
	stationGuestStretch = "stretch"
	stationGuestTwin    = "twin"
	stationGuestEra     = "era"
	stationGuestDeepCut = "deep-cut"
	stationGuestTwofer  = "twofer"

	stationShuffleOff       = "off"
	stationShuffleSmart     = "smart"
	stationShuffleDiscovery = "discovery"

	stationRecentCooldownShort  = 6 * time.Hour
	stationRecentCooldownMedium = 24 * time.Hour
	stationRecentCooldownLong   = 72 * time.Hour

	stationArtistCooldownGap = 2
	stationSequencerWindow   = 12
	stationAdventureBeam     = 4
)

type stationSignals struct {
	engagement  map[store.MediaID]store.StationMediaEngagement
	sonic       map[store.MediaID][]float32
	audioFields map[store.MediaID]map[string]float64
	artistOf    map[store.MediaID]string
	artistTitle map[store.MediaID]string
	albumOf     map[store.MediaID]string
	preferSet   map[store.MediaID]bool
	avoidSet    map[store.MediaID]bool
	earlySet    map[store.MediaID]bool
	preferVec   []float32
	negativeVec []float32
	preferEnts  map[store.EntityID]float64
	negativeEnt map[store.EntityID]float64
	destVec     []float32
	destMedia   map[store.MediaID]bool
	destEnts    map[store.EntityID]float64
	startVec    []float32
	now         time.Time
}

func (h *Handler) loadStationSignals(
	ctx context.Context,
	scope auth.Scope,
	filter store.LibraryFilter,
	pool stationPool,
	candidates []store.Media,
	tuning stationTuning,
	destMediaIDs []store.MediaID,
	now time.Time,
) stationSignals {
	sig := stationSignals{
		engagement:  map[store.MediaID]store.StationMediaEngagement{},
		sonic:       map[store.MediaID][]float32{},
		audioFields: map[store.MediaID]map[string]float64{},
		artistOf:    map[store.MediaID]string{},
		artistTitle: map[store.MediaID]string{},
		albumOf:     map[store.MediaID]string{},
		preferSet:   map[store.MediaID]bool{},
		avoidSet:    map[store.MediaID]bool{},
		earlySet:    map[store.MediaID]bool{},
		preferEnts:  map[store.EntityID]float64{},
		negativeEnt: map[store.EntityID]float64{},
		destMedia:   map[store.MediaID]bool{},
		destEnts:    map[store.EntityID]float64{},
		now:         now,
	}
	allIDs := make([]store.MediaID, 0, len(candidates)+len(tuning.PreferMediaIDs)+len(tuning.AvoidMediaIDs)+len(tuning.EarlySkipMediaIDs)+len(destMediaIDs))
	seen := make(map[store.MediaID]bool, len(candidates))
	addID := func(id store.MediaID) {
		if id != "" && !seen[id] {
			seen[id] = true
			allIDs = append(allIDs, id)
		}
	}
	for _, m := range candidates {
		addID(m.ID)
	}
	for _, id := range destMediaIDs {
		addID(id)
		sig.destMedia[id] = true
	}

	// Resolve client feedback IDs through the sealed-free music filter so an
	// out-of-scope or Sealed ID never influences scoring or leaks existence.
	feedbackRaw := make([]store.MediaID, 0, len(tuning.PreferMediaIDs)+len(tuning.AvoidMediaIDs)+len(tuning.EarlySkipMediaIDs))
	for _, id := range tuning.PreferMediaIDs {
		feedbackRaw = append(feedbackRaw, store.MediaID(id))
	}
	for _, id := range tuning.AvoidMediaIDs {
		feedbackRaw = append(feedbackRaw, store.MediaID(id))
	}
	for _, id := range tuning.EarlySkipMediaIDs {
		feedbackRaw = append(feedbackRaw, store.MediaID(id))
	}
	visibleFeedback := map[store.MediaID]store.Media{}
	if len(feedbackRaw) > 0 {
		if m, err := h.store.MediaByIDs(ctx, feedbackRaw, filter); err == nil {
			visibleFeedback = m
		}
	}
	for _, raw := range tuning.PreferMediaIDs {
		id := store.MediaID(raw)
		if _, ok := visibleFeedback[id]; ok {
			sig.preferSet[id] = true
			addID(id)
		}
	}
	for _, raw := range tuning.AvoidMediaIDs {
		id := store.MediaID(raw)
		if _, ok := visibleFeedback[id]; ok {
			sig.avoidSet[id] = true
			addID(id)
		}
	}
	for _, raw := range tuning.EarlySkipMediaIDs {
		id := store.MediaID(raw)
		if _, ok := visibleFeedback[id]; ok {
			sig.earlySet[id] = true
			addID(id)
		}
	}

	if eng, err := h.store.StationEngagement(ctx, scope.ProfileID, filter, allIDs); err == nil {
		sig.engagement = eng
		for id, e := range eng {
			if e.EarlySkip {
				sig.earlySet[id] = true
			}
		}
	}
	if vecs, err := h.store.MediaEmbeddings(ctx, filter, store.SonicEmbeddingKind, allIDs); err == nil {
		for id, vec := range vecs {
			if normVec := normalizeFloat32Vec(vec); normVec != nil {
				sig.sonic[id] = normVec
			}
		}
	}
	if fields, err := h.store.MediaNumericFields(ctx, filter, allIDs, []string{"bpm", "tempo", "energy", "valence", "loudness"}); err == nil {
		sig.audioFields = fields
	}

	// Merge Entity links for feedback/destination items alongside pool.links.
	extraLinkIDs := make([]store.MediaID, 0)
	for _, id := range allIDs {
		if _, ok := pool.links[id]; !ok {
			extraLinkIDs = append(extraLinkIDs, id)
		}
	}
	extraLinks := map[store.MediaID][]store.MediaEntityLink{}
	if len(extraLinkIDs) > 0 {
		if loaded, err := h.store.MediaEntityLinks(ctx, extraLinkIDs); err == nil {
			extraLinks = loaded
		}
	}
	archetypeOf := h.stationArchetypeLookup(ctx)
	linksFor := func(id store.MediaID) []store.MediaEntityLink {
		if l, ok := pool.links[id]; ok {
			return l
		}
		return extraLinks[id]
	}
	archetypeFor := func(link store.MediaEntityLink) string {
		if a, ok := pool.archetypes[link.EntityID]; ok && a != "" {
			return a
		}
		return archetypeOf(link.LibraryID, link.Kind)
	}

	for _, m := range candidates {
		for _, link := range linksFor(m.ID) {
			arch := archetypeFor(link)
			if (arch == "person" || link.Kind == "artist") && sig.artistOf[m.ID] == "" {
				sig.artistOf[m.ID] = string(link.EntityID)
				sig.artistTitle[m.ID] = link.Title
			}
			if (arch == "container" || link.Kind == "album") && sig.albumOf[m.ID] == "" {
				sig.albumOf[m.ID] = string(link.EntityID)
			}
		}
	}

	// Build positive/negative/start/destination centroids & entity profiles.
	var preferIDs, negativeIDs, startIDs []store.MediaID
	for id := range sig.preferSet {
		preferIDs = append(preferIDs, id)
		for _, link := range linksFor(id) {
			sig.preferEnts[link.EntityID] += stationArchetypeWeight(archetypeFor(link))
		}
	}
	for id := range sig.avoidSet {
		negativeIDs = append(negativeIDs, id)
		for _, link := range linksFor(id) {
			sig.negativeEnt[link.EntityID] += stationArchetypeWeight(archetypeFor(link))
		}
	}
	for id := range sig.earlySet {
		negativeIDs = append(negativeIDs, id)
		for _, link := range linksFor(id) {
			sig.negativeEnt[link.EntityID] += 0.6 * stationArchetypeWeight(archetypeFor(link))
		}
	}
	for id := range pool.seedMedia {
		startIDs = append(startIDs, id)
	}
	for id := range sig.destMedia {
		for _, link := range linksFor(id) {
			sig.destEnts[link.EntityID] += stationArchetypeWeight(archetypeFor(link))
		}
	}
	sig.preferVec = meanUnitVec(preferIDs, sig.sonic)
	sig.negativeVec = meanUnitVec(negativeIDs, sig.sonic)
	sig.startVec = meanUnitVec(startIDs, sig.sonic)
	sig.destVec = meanUnitVec(destMediaIDs, sig.sonic)
	return sig
}

func (s stationSignals) energyOf(id store.MediaID) (float64, bool) {
	fields := s.audioFields[id]
	if fields != nil {
		if e, ok := fields["energy"]; ok {
			if e > 1.0 && e <= 100.0 {
				e /= 100.0
			}
			return clamp01(e), true
		}
		if bpm, ok := fields["bpm"]; ok && bpm > 0 {
			return clamp01((bpm - 60.0) / 100.0), true
		}
		if tempo, ok := fields["tempo"]; ok && tempo > 0 {
			return clamp01((tempo - 60.0) / 100.0), true
		}
	}
	if vec := s.sonic[id]; len(vec) > 0 {
		// Deterministic energy proxy from the normalized sonic vector's even/odd balance.
		var pos float64
		for i, v := range vec {
			if i%2 == 0 {
				pos += float64(v)
			}
		}
		return clamp01(0.5 + pos*0.35), true
	}
	return 0.5, false
}

func (s stationSignals) bpmOf(id store.MediaID) (float64, bool) {
	fields := s.audioFields[id]
	if fields == nil {
		return 0, false
	}
	if bpm, ok := fields["bpm"]; ok && bpm > 0 {
		return bpm, true
	}
	if tempo, ok := fields["tempo"]; ok && tempo > 0 {
		return tempo, true
	}
	return 0, false
}

func (s stationSignals) sonicSim(a, b store.MediaID) (float64, bool) {
	va, oka := s.sonic[a]
	vb, okb := s.sonic[b]
	if !oka || !okb || len(va) == 0 || len(va) != len(vb) {
		return 0, false
	}
	return cosineDot(va, vb), true
}

func (s stationSignals) transitionAffinity(a, b store.MediaID) float64 {
	bonus := 0.0
	if sim, ok := s.sonicSim(a, b); ok {
		bonus += sim * 1.8
	}
	ea, hasA := s.energyOf(a)
	eb, hasB := s.energyOf(b)
	if hasA && hasB {
		bonus += (1.0 - math.Abs(ea-eb)) * 0.9
	}
	ba, hasBA := s.bpmOf(a)
	bb, hasBB := s.bpmOf(b)
	if hasBA && hasBB && ba > 0 && bb > 0 {
		diff := math.Abs(ba-bb) / max(ba, bb)
		bonus += (1.0 - min(diff*2.0, 1.0)) * 0.7
	}
	return bonus
}

// applyStationDJTuning adjusts scores using the Live Vibe Tuner, multi-seed
// affinity, recent-play cooldown, early-skip soft-negative clustering, outward
// drift, preset mood/time-of-day, and Guest DJ rules. It is strictly ranking-only.
func applyStationDJTuning(
	scored []stationScored,
	pool stationPool,
	sig stationSignals,
	tuning stationTuning,
) {
	drift := min(float64(max(0, tuning.SessionDepth)), 10.0) * 0.12
	spread := strings.ToLower(strings.TrimSpace(tuning.Spread))
	familiarity := strings.ToLower(strings.TrimSpace(tuning.Familiarity))
	energy := strings.ToLower(strings.TrimSpace(tuning.Energy))
	guestDJ := strings.ToLower(strings.TrimSpace(tuning.GuestDJ))

	// Preset time-of-day gently nudges energy when energy isn't explicitly overridden.
	effectiveEnergy := energy
	if effectiveEnergy == "" && pool.presetKind == stationPresetTimeOfDay {
		switch pool.presetSlot {
		case "morning", "afternoon":
			effectiveEnergy = "energetic"
		case "late-night":
			effectiveEnergy = "chill"
		}
	}

	for i := range scored {
		c := &scored[i]
		m := c.item
		eng := sig.engagement[m.ID]

		// 1. Preset priority (Forgotten Favorites, Deep Cuts, Heavy Rotation).
		if p := pool.presetPriority[m.ID]; p != 0 {
			c.score += p
		}

		// 2. Spread & outward drift scaling on the base score.
		jitter := float64(c.key%1000) / 1000.0
		switch spread {
		case "tight":
			c.score = c.score*1.35 - jitter*1.0
		case "wild":
			c.score = c.score*max(0.35, 0.65-drift*0.2) + jitter*(2.5+drift*1.5)
		default:
			if drift > 0 {
				c.score = c.score*max(0.6, 1.0-drift*0.25) + jitter*(drift*1.2)
				if !pool.seedMedia[m.ID] && sig.artistOf[m.ID] != "" && sig.artistOf[m.ID] != string(pool.seedEntity) {
					c.score += drift * 1.5
				}
			}
		}

		// 3. Familiarity mode.
		switch familiarity {
		case "familiar":
			if eng.PlayCount > 0 || eng.Completed {
				c.score += 3.0 + float64(min(eng.PlayCount, 10))*0.4
			} else {
				c.score -= 1.5
			}
		case "discovery":
			if eng.PlayCount == 0 && !eng.Completed {
				c.score += 3.5
				if c.reason.key == l10n.StationReasonPicked {
					c.reason = stationReason{key: l10n.StationReasonDiscovery}
				}
			} else {
				c.score -= 1.0 + float64(min(eng.PlayCount, 10))*0.45
			}
		}

		// 4. Energy mode.
		if eVal, hasE := sig.energyOf(m.ID); hasE {
			switch effectiveEnergy {
			case "chill":
				c.score += (1.0 - eVal) * 4.0
			case "energetic":
				c.score += eVal * 4.0
			}
		}

		// 5. Recent-play cooldown (avoid repeating tracks just heard).
		if !eng.LastPlayedAt.IsZero() && !c.lead {
			age := sig.now.Sub(eng.LastPlayedAt)
			if age >= 0 {
				cooldownScale := 1.0
				if familiarity == "familiar" {
					cooldownScale = 0.45
				}
				switch {
				case age < stationRecentCooldownShort:
					c.score -= 6.0 * cooldownScale
				case age < stationRecentCooldownMedium:
					c.score -= 3.5 * cooldownScale
				case age < stationRecentCooldownLong:
					c.score -= 1.5 * cooldownScale
				}
			}
		}

		// 6. Live "More like this" / "Less like this" & early-skip soft-negative clustering.
		if sig.preferSet[m.ID] {
			c.score += 6.0
		}
		if sig.avoidSet[m.ID] {
			c.score -= 50.0
		}
		if sig.earlySet[m.ID] {
			c.score -= 8.0
		}
		if len(sig.preferVec) > 0 {
			if vec := sig.sonic[m.ID]; len(vec) == len(sig.preferVec) {
				sim := cosineDot(vec, sig.preferVec)
				if sim > 0.3 {
					c.score += sim * 4.5
				}
			}
		}
		if len(sig.negativeVec) > 0 {
			if vec := sig.sonic[m.ID]; len(vec) == len(sig.negativeVec) {
				sim := cosineDot(vec, sig.negativeVec)
				if sim > 0.35 {
					c.score -= sim * 4.0
				}
			}
		}
		for _, link := range pool.links[m.ID] {
			if w := sig.preferEnts[link.EntityID]; w > 0 {
				c.score += min(w, 6.0) * 0.65
			}
			if w := sig.negativeEnt[link.EntityID]; w > 0 {
				c.score -= min(w, 6.0) * 0.55
			}
		}

		// 7. Guest DJ modifiers.
		switch guestDJ {
		case stationGuestDeepCut:
			if eng.PlayCount == 0 && !eng.Completed {
				c.score += 3.5
				if c.reason.key == l10n.StationReasonPicked {
					c.reason = stationReason{key: l10n.StationReasonDiscovery}
				}
			} else if eng.PlayCount > 2 {
				c.score -= 2.5
			}
		case stationGuestEra:
			if pool.seedYear > 0 && m.Year > 0 {
				if m.Year/10 == pool.seedYear/10 {
					c.score += 4.5
				} else if abs(m.Year-pool.seedYear) <= 5 {
					c.score += 2.5
				} else {
					c.score -= 2.0
				}
			}
		case stationGuestStretch:
			if !pool.seedMedia[m.ID] {
				if len(sig.startVec) > 0 {
					if vec := sig.sonic[m.ID]; len(vec) == len(sig.startVec) {
						sim := cosineDot(vec, sig.startVec)
						// Reward the sweet spot between 0.25 and 0.75 similarity.
						if sim >= 0.2 && sim <= 0.8 {
							c.score += 2.8
						}
					}
				}
				if pool.seedYear > 0 && m.Year > 0 && abs(m.Year-pool.seedYear) >= 8 {
					c.score += 1.5
				}
			}
		}
	}
}

// orderStationCandidates applies ranking, Sonic Adventure A->B pathing,
// Even-Interval Artist Merge-Shuffle, or DJ Anti-Clump sequencing.
func orderStationCandidates(
	scored []stationScored,
	pool stationPool,
	sig stationSignals,
	tuning stationTuning,
	rankSeed uint64,
) []stationScored {
	if len(scored) <= 1 {
		return scored
	}
	// Preserve existing rankStationCandidates base order first (leads, preferRecent, score, key).
	rankStationCandidates(scored, tuning)

	if len(sig.destMedia) > 0 && tuning.DestinationSeed != nil {
		return sequenceSonicAdventure(scored, pool, sig)
	}

	shuffleMode := strings.ToLower(strings.TrimSpace(tuning.ShuffleMode))
	if shuffleMode == stationShuffleSmart || shuffleMode == stationShuffleDiscovery {
		ordered := evenIntervalArtistShuffle(scored, sig, rankSeed)
		ordered = repairAdjacentClumps(ordered, sig, strings.ToLower(strings.TrimSpace(tuning.GuestDJ)) == stationGuestTwofer)
		if shuffleMode == stationShuffleDiscovery {
			ordered = injectDiscoveryShuffle(ordered, pool, sig)
		}
		return ordered
	}

	return sequenceDJAntiClump(scored, pool, sig, tuning, false)
}

// repairAdjacentClumps removes back-to-back artist or album collisions after
// even-interval merge-shuffle without draining minority artists from the tail.
func repairAdjacentClumps(ordered []stationScored, sig stationSignals, allowTwofer bool) []stationScored {
	if len(ordered) <= 2 {
		return ordered
	}
	out := append([]stationScored(nil), ordered...)
	artistOf := func(c stationScored) string { return sig.artistOf[c.item.ID] }
	albumOf := func(c stationScored) string { return sig.albumOf[c.item.ID] }
	clashesAt := func(idx int, cand stationScored) bool {
		a := artistOf(cand)
		alb := albumOf(cand)
		if idx > 0 {
			if a != "" && a == artistOf(out[idx-1]) && !allowTwofer {
				return true
			}
			if alb != "" && alb == albumOf(out[idx-1]) {
				return true
			}
		}
		if idx+1 < len(out) {
			if a != "" && a == artistOf(out[idx+1]) && !allowTwofer {
				return true
			}
			if alb != "" && alb == albumOf(out[idx+1]) {
				return true
			}
		}
		return false
	}

	for i := 1; i < len(out); i++ {
		if out[i].lead {
			continue
		}
		prevA := artistOf(out[i-1])
		curA := artistOf(out[i])
		prevAlb := albumOf(out[i-1])
		curAlb := albumOf(out[i])
		artistClash := !allowTwofer && curA != "" && curA == prevA
		albumClash := curAlb != "" && curAlb == prevAlb
		if !artistClash && !albumClash {
			continue
		}
		// 1. Prefer swapping with the nearest item (forward first, then backward)
		// that resolves i without creating a new clash at j.
		swapped := false
		for d := 1; d < len(out); d++ {
			for _, j := range []int{i + d, i - d} {
				if j <= 0 || j >= len(out) || j == i || out[j].lead {
					continue
				}
				if !clashesAt(i, out[j]) && !clashesAt(j, out[i]) {
					out[i], out[j] = out[j], out[i]
					swapped = true
					break
				}
			}
			if swapped {
				break
			}
		}
		if swapped {
			continue
		}
		// 2. Otherwise pull a non-clashing item from a multi-non-clashing run
		// (where removing j does not join two identical artists/albums) into slot i.
		for j := 1; j < len(out); j++ {
			if j == i || j == i-1 || out[j].lead {
				continue
			}
			// Removing j joins j-1 and j+1; only do it if they do not clash.
			if j+1 < len(out) {
				aPrev, aNext := artistOf(out[j-1]), artistOf(out[j+1])
				albPrev, albNext := albumOf(out[j-1]), albumOf(out[j+1])
				if (!allowTwofer && aPrev != "" && aPrev == aNext) || (albPrev != "" && albPrev == albNext) {
					continue
				}
			}
			cand := out[j]
			a, alb := artistOf(cand), albumOf(cand)
			if (!allowTwofer && a != "" && (a == prevA || a == curA)) || (alb != "" && (alb == prevAlb || alb == curAlb)) {
				continue
			}
			out = slices.Delete(out, j, j+1)
			insertAt := i
			if j < i {
				insertAt = i - 1
			}
			out = slices.Insert(out, insertAt, cand)
			break
		}
	}
	return out
}

// evenIntervalArtistShuffle groups tracks by artist and places each artist's k
// tracks at (i + jitter)/k on [0, 1] before merge-sorting, guaranteeing even
// artist spread from start to finish with zero tail clumping.
func evenIntervalArtistShuffle(scored []stationScored, sig stationSignals, rankSeed uint64) []stationScored {
	if len(scored) <= 2 {
		return scored
	}
	var leads []stationScored
	groups := map[string][]stationScored{}
	for _, c := range scored {
		if c.lead {
			leads = append(leads, c)
			continue
		}
		artist := sig.artistOf[c.item.ID]
		if artist == "" {
			artist = "__unique:" + string(c.item.ID)
		}
		groups[artist] = append(groups[artist], c)
	}
	type placed struct {
		pos  float64
		item stationScored
	}
	merged := make([]placed, 0, len(scored)-len(leads))
	artistKeys := make([]string, 0, len(groups))
	for a := range groups {
		artistKeys = append(artistKeys, a)
	}
	sort.Strings(artistKeys)
	for _, artist := range artistKeys {
		items := groups[artist]
		// Order tracks within one artist deterministically by rankKey, avoiding
		// adjacent tracks from the same album when possible.
		sort.SliceStable(items, func(i, j int) bool {
			return items[i].key < items[j].key
		})
		items = separateAlbums(items, sig)
		k := float64(len(items))
		for i, c := range items {
			// Deterministic jitter in [0.15, 0.85] keeps slots inside each [i/k, (i+1)/k] band.
			jRaw := float64(stationRankKey(c.item.ID, rankSeed^0x9e3779b97f4a7c15)%1000) / 1000.0
			jitter := 0.15 + jRaw*0.70
			merged = append(merged, placed{pos: (float64(i) + jitter) / k, item: c})
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].pos != merged[j].pos {
			return merged[i].pos < merged[j].pos
		}
		return merged[i].item.key < merged[j].item.key
	})
	out := make([]stationScored, 0, len(scored))
	out = append(out, leads...)
	for _, p := range merged {
		out = append(out, p.item)
	}
	return out
}

func separateAlbums(items []stationScored, sig stationSignals) []stationScored {
	if len(items) <= 2 {
		return items
	}
	remaining := append([]stationScored(nil), items...)
	out := make([]stationScored, 0, len(items))
	lastAlbum := ""
	for len(remaining) > 0 {
		pick := 0
		if lastAlbum != "" {
			for i, c := range remaining {
				if alb := sig.albumOf[c.item.ID]; alb != lastAlbum {
					pick = i
					break
				}
			}
		}
		chosen := remaining[pick]
		out = append(out, chosen)
		if alb := sig.albumOf[chosen.item.ID]; alb != "" {
			lastAlbum = alb
		}
		remaining = slices.Delete(remaining, pick, pick+1)
	}
	return out
}

// sequenceDJAntiClump walks the ranked list greedily, enforcing artist and
// album cooldowns (when alternatives exist), smooth sonic/energy/tempo bridging,
// and Guest DJ sequencing (such as twofer or twin).
func sequenceDJAntiClump(
	scored []stationScored,
	pool stationPool,
	sig stationSignals,
	tuning stationTuning,
	preserveEvenSpread bool,
) []stationScored {
	if len(scored) <= 2 {
		return scored
	}
	guestDJ := strings.ToLower(strings.TrimSpace(tuning.GuestDJ))
	twoferMode := guestDJ == stationGuestTwofer
	twinMode := guestDJ == stationGuestTwin

	out := make([]stationScored, 0, len(scored))
	remaining := append([]stationScored(nil), scored...)
	for len(remaining) > 0 && remaining[0].lead {
		out = append(out, remaining[0])
		remaining = remaining[1:]
	}

	windowSize := stationSequencerWindow
	if preserveEvenSpread {
		windowSize = 6
	}
	if twinMode {
		windowSize = min(len(remaining), 24)
	}

	twoferStreak := 0
	for len(remaining) > 0 {
		var prev *stationScored
		if len(out) > 0 {
			prev = &out[len(out)-1]
		}
		prevArtist := ""
		prevAlbum := ""
		if prev != nil {
			prevArtist = sig.artistOf[prev.item.ID]
			prevAlbum = sig.albumOf[prev.item.ID]
		}

		// Twofer Guest DJ: try to pair exactly 2 tracks by the same artist.
		if twoferMode && prevArtist != "" && twoferStreak == 1 {
			twoferIdx := -1
			for i, cand := range remaining {
				if sig.artistOf[cand.item.ID] == prevArtist {
					twoferIdx = i
					break
				}
			}
			if twoferIdx >= 0 {
				chosen := remaining[twoferIdx]
				if title := sig.artistTitle[chosen.item.ID]; title != "" && !chosen.lead {
					chosen.reason = stationReason{key: l10n.StationReasonTwofer, args: l10n.Args{"title": title}}
				}
				out = append(out, chosen)
				remaining = slices.Delete(remaining, twoferIdx, twoferIdx+1)
				twoferStreak = 2
				continue
			}
		}

		recentArtists := make(map[string]bool)
		gap := stationArtistCooldownGap
		if twoferMode {
			gap = 1
		}
		for k := len(out) - 1; k >= 0 && len(out)-k <= gap; k-- {
			if a := sig.artistOf[out[k].item.ID]; a != "" {
				recentArtists[a] = true
			}
		}

		searchLimit := min(len(remaining), windowSize)
		bestIdx := 0
		bestCost := -math.MaxFloat64
		hasNonClumpArtist := false
		for _, cand := range remaining {
			a := sig.artistOf[cand.item.ID]
			if a == "" || !recentArtists[a] {
				hasNonClumpArtist = true
				break
			}
		}

		scanN := searchLimit
		if hasNonClumpArtist && prevArtist != "" && recentArtists[prevArtist] {
			// If top window all repeats the artist, scan further so back-to-back artists are avoided.
			allRepeat := true
			for i := 0; i < searchLimit; i++ {
				a := sig.artistOf[remaining[i].item.ID]
				if a == "" || !recentArtists[a] {
					allRepeat = false
					break
				}
			}
			if allRepeat {
				scanN = len(remaining)
			}
		}

		for i := 0; i < scanN; i++ {
			cand := remaining[i]
			// Preserve hard tuning.bias priority when PreferRecent is active and scores match/differ cleanly.
			val := cand.score*0.6 - float64(i)*0.45
			if tuning.PreferRecent {
				val += float64(cand.item.Year) * 0.25
			}
			if prev != nil {
				bridge := sig.transitionAffinity(prev.item.ID, cand.item.ID)
				if twinMode {
					bridge *= 2.5
				}
				val += bridge
			}
			candArtist := sig.artistOf[cand.item.ID]
			candAlbum := sig.albumOf[cand.item.ID]
			if candArtist != "" && recentArtists[candArtist] {
				if candArtist == prevArtist {
					val -= 100.0
				} else {
					val -= 18.0
				}
			}
			if candAlbum != "" && candAlbum == prevAlbum {
				val -= 12.0
			}
			if val > bestCost {
				bestCost = val
				bestIdx = i
			}
		}

		chosen := remaining[bestIdx]
		out = append(out, chosen)
		remaining = slices.Delete(remaining, bestIdx, bestIdx+1)
		chosenArtist := sig.artistOf[chosen.item.ID]
		if chosenArtist != "" && chosenArtist == prevArtist {
			twoferStreak++
		} else if chosenArtist != "" {
			twoferStreak = 1
		} else {
			twoferStreak = 0
		}
	}
	return out
}

// injectDiscoveryShuffle rearranges the sequence so every 3rd slot (indices 2, 5, 8, ...)
// highlights an unplayed / non-seed-artist sonically matched discovery track when available.
func injectDiscoveryShuffle(ordered []stationScored, pool stationPool, sig stationSignals) []stationScored {
	if len(ordered) < 3 {
		return ordered
	}
	isDiscoveryCand := func(c stationScored) bool {
		if c.lead {
			return false
		}
		if (pool.seed.kind == "track" || pool.seed.kind == "media" || pool.seed.kind == "sonic") && pool.seedMedia[c.item.ID] {
			return false
		}
		eng := sig.engagement[c.item.ID]
		return eng.PlayCount == 0 && !eng.Completed
	}
	out := append([]stationScored(nil), ordered...)
	for slot := 2; slot < len(out); slot += 3 {
		if isDiscoveryCand(out[slot]) {
			out[slot].reason = stationReason{key: l10n.StationReasonDiscovery}
			continue
		}
		prevID := out[slot-1].item.ID
		bestIdx := -1
		bestSim := -math.MaxFloat64
		for j := slot + 1; j < len(out); j++ {
			if !isDiscoveryCand(out[j]) {
				continue
			}
			// Avoid placing same artist as slot-1 or slot+1 if possible.
			candArtist := sig.artistOf[out[j].item.ID]
			if candArtist != "" && candArtist == sig.artistOf[prevID] {
				continue
			}
			sim := sig.transitionAffinity(prevID, out[j].item.ID) + out[j].score*0.1
			if sim > bestSim {
				bestSim = sim
				bestIdx = j
			}
		}
		if bestIdx > slot {
			pick := out[bestIdx]
			pick.reason = stationReason{key: l10n.StationReasonDiscovery}
			out = slices.Delete(out, bestIdx, bestIdx+1)
			out = slices.Insert(out, slot, pick)
		}
	}
	return out
}

// sequenceSonicAdventure walks a beam-search path across the sonic similarity
// graph (falling back to entity/era interpolation when sonic vectors are absent)
// from the starting seed to the destination seed.
func sequenceSonicAdventure(scored []stationScored, pool stationPool, sig stationSignals) []stationScored {
	if len(scored) <= 2 {
		return scored
	}
	byID := make(map[store.MediaID]stationScored, len(scored))
	for _, c := range scored {
		byID[c.item.ID] = c
	}

	targetLen := min(len(scored), stationWindowSize)
	type beamState struct {
		path   []store.MediaID
		used   map[store.MediaID]bool
		cost   float64
		artist string
		album  string
	}

	// Start with lead seed track(s) if present, else top-scoring start candidate.
	var first store.MediaID
	for _, c := range scored {
		if c.lead {
			first = c.item.ID
			break
		}
	}
	if first == "" {
		first = scored[0].item.ID
	}

	beams := []beamState{{
		path:   []store.MediaID{first},
		used:   map[store.MediaID]bool{first: true},
		cost:   0,
		artist: sig.artistOf[first],
		album:  sig.albumOf[first],
	}}

	targetProgressPull := func(id store.MediaID, t float64) float64 {
		// Dist to start vs dist to destination along normalized progress t in [0, 1].
		if len(sig.startVec) > 0 && len(sig.destVec) > 0 {
			if vec := sig.sonic[id]; len(vec) == len(sig.destVec) {
				dStart := 1.0 - cosineDot(vec, sig.startVec)
				dDest := 1.0 - cosineDot(vec, sig.destVec)
				return (1.0-t)*dStart + t*dDest
			}
		}
		// Entity-overlap fallback when sonic vectors are unavailable.
		var startHits, destHits float64
		for _, link := range pool.links[id] {
			if pool.profile[link.EntityID] > 0 {
				startHits += 1.0
			}
			if sig.destEnts[link.EntityID] > 0 {
				destHits += 1.0
			}
		}
		startCost := 1.0 / (1.0 + startHits)
		destCost := 1.0 / (1.0 + destHits)
		if sig.destMedia[id] {
			destCost = 0
		}
		return (1.0-t)*startCost + t*destCost
	}

	for step := 1; step < targetLen; step++ {
		t := float64(step) / float64(max(1, targetLen-1))
		var nextBeams []beamState
		for _, b := range beams {
			prevID := b.path[len(b.path)-1]
			type edge struct {
				id   store.MediaID
				cost float64
			}
			var edges []edge
			for _, c := range scored {
				id := c.item.ID
				if b.used[id] {
					continue
				}
				// Hold explicit destination track(s) for the final third when other tracks exist.
				if sig.destMedia[id] && t < 0.65 && len(scored)-step > len(sig.destMedia) {
					continue
				}
				stepDist := 1.0 - min(max(sig.transitionAffinity(prevID, id)/2.5, -1.0), 1.0)
				pull := targetProgressPull(id, t) * 1.6
				penalty := 0.0
				if a := sig.artistOf[id]; a != "" && a == b.artist {
					penalty += 1.5
				}
				if alb := sig.albumOf[id]; alb != "" && alb == b.album {
					penalty += 0.8
				}
				if sig.destMedia[id] && t >= 0.75 {
					pull -= 0.8
				}
				edges = append(edges, edge{id: id, cost: stepDist + pull + penalty})
			}
			if len(edges) == 0 {
				for _, c := range scored {
					if !b.used[c.item.ID] {
						edges = append(edges, edge{id: c.item.ID, cost: targetProgressPull(c.item.ID, t)})
					}
				}
			}
			sort.Slice(edges, func(i, j int) bool {
				if edges[i].cost != edges[j].cost {
					return edges[i].cost < edges[j].cost
				}
				return edges[i].id < edges[j].id
			})
			limit := min(len(edges), stationAdventureBeam)
			for i := 0; i < limit; i++ {
				id := edges[i].id
				used := make(map[store.MediaID]bool, len(b.used)+1)
				for k, v := range b.used {
					used[k] = v
				}
				used[id] = true
				path := append(append([]store.MediaID(nil), b.path...), id)
				nextBeams = append(nextBeams, beamState{
					path:   path,
					used:   used,
					cost:   b.cost + edges[i].cost,
					artist: sig.artistOf[id],
					album:  sig.albumOf[id],
				})
			}
		}
		if len(nextBeams) == 0 {
			break
		}
		sort.Slice(nextBeams, func(i, j int) bool {
			if nextBeams[i].cost != nextBeams[j].cost {
				return nextBeams[i].cost < nextBeams[j].cost
			}
			return nextBeams[i].path[len(nextBeams[i].path)-1] < nextBeams[j].path[len(nextBeams[j].path)-1]
		})
		if len(nextBeams) > stationAdventureBeam {
			nextBeams = nextBeams[:stationAdventureBeam]
		}
		beams = nextBeams
	}

	if len(beams) == 0 {
		return scored
	}
	best := beams[0]
	out := make([]stationScored, 0, len(scored))
	for idx, id := range best.path {
		c := byID[id]
		if idx > 0 && !c.lead && !sig.destMedia[id] {
			c.reason = stationReason{key: l10n.StationReasonBridge}
		}
		out = append(out, c)
	}
	for _, c := range scored {
		if !best.used[c.item.ID] {
			out = append(out, c)
		}
	}
	return out
}

func normalizeFloat32Vec(v []float32) []float32 {
	if len(v) == 0 {
		return nil
	}
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return nil
	}
	inv := float32(1.0 / math.Sqrt(sum))
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}

func meanUnitVec(ids []store.MediaID, vecs map[store.MediaID][]float32) []float32 {
	var sum []float64
	for _, id := range ids {
		v := vecs[id]
		if len(v) == 0 {
			continue
		}
		if sum == nil {
			sum = make([]float64, len(v))
		} else if len(v) != len(sum) {
			continue
		}
		for i, x := range v {
			sum[i] += float64(x)
		}
	}
	if sum == nil {
		return nil
	}
	raw := make([]float32, len(sum))
	for i, x := range sum {
		raw[i] = float32(x)
	}
	return normalizeFloat32Vec(raw)
}

func cosineDot(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
