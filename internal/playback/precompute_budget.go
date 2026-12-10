package playback

import "math"

// Adaptive budget defaults for the precomputed rendition cache (CORE-4029).
const (
	// PrecomputeBudgetDiskShare is the share of the space the cache could use
	// on its volume (free bytes plus the ready cache) that the default budget
	// may take.
	PrecomputeBudgetDiskShare = 0.25
	// PrecomputeBudgetFreeFloor is the free space the cache always leaves on
	// its volume, explicit budget or not: under it the budget shrinks below
	// the ready cache so the next pass evicts.
	PrecomputeBudgetFreeFloor int64 = 5 << 30
)

// EffectivePrecomputeBudget is the cache budget a pass and admission use.
// configured is the operator cap (or the built-in default when explicit is
// false). Without an explicit cap the budget is also held to
// PrecomputeBudgetDiskShare of free plus ready bytes, so a small volume gets a
// small cache. Either way, when free space is under PrecomputeBudgetFreeFloor
// the budget drops to the ready bytes less the shortfall, so the cache gives
// space back under disk pressure. diskKnown false (the volume could not be
// probed) leaves configured unchanged.
func EffectivePrecomputeBudget(configured int64, explicit bool, freeBytes, readyBytes int64, diskKnown bool) int64 {
	if configured <= 0 {
		return 0
	}
	if !diskKnown || freeBytes < 0 || readyBytes < 0 {
		return configured
	}
	budget := configured
	if !explicit {
		usable := freeBytes + readyBytes
		if usable < 0 { // overflow: more space than any budget
			usable = math.MaxInt64
		}
		budget = min(budget, int64(float64(usable)*PrecomputeBudgetDiskShare))
	}
	if shortfall := PrecomputeBudgetFreeFloor - freeBytes; shortfall > 0 {
		budget = min(budget, max(readyBytes-shortfall, 0))
	}
	return max(budget, 0)
}
