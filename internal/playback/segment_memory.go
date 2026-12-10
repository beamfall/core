package playback

import "fmt"

// Segment memory sizing (CORE-4030). A session's live set is the encode-ahead
// window plus the rewind window: about 26 four-second segments, roughly
// 100 MiB at 1080p and 330 MiB at 4K.
const (
	// SegmentMemorySessionLimit caps one session's memory-held segments.
	SegmentMemorySessionLimit = 384 << 20
	// SegmentMemoryDefaultLimit is the global cap memory mode uses, and the
	// most auto mode derives.
	SegmentMemoryDefaultLimit = 2 << 30
	// SegmentMemoryAutoMinimum is the least auto mode turns memory on for:
	// below it a single 1080p session would already spill.
	SegmentMemoryAutoMinimum = 256 << 20
	// segmentMemoryHeapFactor is what a full store costs in Go heap per byte
	// held (CORE-4036). Evicted segments stay on the heap until the next GC,
	// and with GOGC=100 and no memory limit the collector lets the heap grow
	// to about twice the live set before it runs. Measured with 1-6 MiB
	// segments churned through eviction at 64 MiB-1 GiB caps (logged by
	// TestSegmentMemoryHeapStaysNearTwiceTheCap): peak heap growth 2.0-2.3x
	// the cap with exact-size segments, 2.3-2.7x with segments grown by
	// append as uploads are. Auto mode divides its share of available memory
	// by this, so a full derived store's heap stays within about a third of
	// available memory (2.7/8), and a configured cap's within about two
	// thirds (2.7/4), where before they reached 2.7/4 and 2.7/2.
	// A soft runtime memory limit would hold the heap lower, but it is
	// process-wide and multiplied the GC count up to sevenfold in the same
	// measurement, so it is left to the operator (GOMEMLIMIT).
	segmentMemoryHeapFactor = 2
)

// SegmentMemoryLimit resolves the transcode segment store setting to a global
// memory cap in bytes, zero meaning segments stay on disk, and says why.
// maxBytes is the configured cap (zero: derived); available is the memory
// the server can still use, when known.
func SegmentMemoryLimit(mode string, maxBytes, available uint64, known bool) (uint64, string) {
	switch mode {
	case "disk":
		return 0, "transcode-segment-store=disk"
	case "memory":
		if maxBytes == 0 {
			maxBytes = SegmentMemoryDefaultLimit
		}
		return maxBytes, "transcode-segment-store=memory"
	}
	if !known {
		return 0, "auto: available memory unknown"
	}
	limit := maxBytes
	if limit == 0 {
		limit = min(SegmentMemoryDefaultLimit, available/4/segmentMemoryHeapFactor)
	} else {
		limit = min(limit, available/2/segmentMemoryHeapFactor)
	}
	if limit < SegmentMemoryAutoMinimum {
		return 0, fmt.Sprintf("auto: %d MiB available is too little", available>>20)
	}
	return limit, fmt.Sprintf("auto: %d MiB available", available>>20)
}
