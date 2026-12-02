package graph

import (
	"context"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/store"
)

// Live schedule read bounds (ADR-0244 D2). A guide grid asks for a few hours
// across the lineup; the slot cap keeps one read bounded whatever the span and
// lineup size, and Truncated tells the client to narrow the window.
const (
	liveScheduleDefaultLimit = 1000
	liveScheduleMaxLimit     = 5000
)

// LiveSourceInfo is the wire shape of one Live Source in a live Library's
// lineup (ADR-0244 D2). It is a file-less Media: ID is its Media ID, which
// playback and the media(id) read take. The opaque locator never reaches the
// wire. Locked is set when a locked certification ceiling keeps the Live Source
// visible but refuses a tune. Now and Next are the slots airing at the read's
// instant and after it, omitted when the guide has none.
type LiveSourceInfo struct {
	ID         string            `json:"id"`
	LibraryID  string            `json:"libraryID"`
	Number     string            `json:"number,omitempty"`
	Title      string            `json:"title"`
	ArtworkURL string            `json:"artworkURL,omitempty"`
	Locked     bool              `json:"locked,omitempty"`
	Now        *ScheduleSlotInfo `json:"now,omitempty"`
	Next       *ScheduleSlotInfo `json:"next,omitempty"`
}

// ScheduleSlotInfo is the wire shape of one Schedule Slot, a guide row of a
// Live Source. It is not a Media. A Withheld slot is one the caller's
// certification ceiling may not see (ADR-0244 D5): it keeps its timing and
// rating and carries no title, text, tags or artwork.
type ScheduleSlotInfo struct {
	LiveSourceID string   `json:"liveSourceID"`
	Start        string   `json:"start"`
	End          string   `json:"end"`
	Title        string   `json:"title,omitempty"`
	Subtitle     string   `json:"subtitle,omitempty"`
	Summary      string   `json:"summary,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	ArtworkURL   string   `json:"artworkURL,omitempty"`
	Rating       string   `json:"rating,omitempty"`
	Withheld     bool     `json:"withheld,omitempty"`
}

// LiveScheduleInfo is one bounded guide-window read. Truncated reports that
// more slots overlap the window than the limit returned.
type LiveScheduleInfo struct {
	From      string             `json:"from"`
	To        string             `json:"to"`
	Slots     []ScheduleSlotInfo `json:"slots"`
	Truncated bool               `json:"truncated"`
}

func (h *Handler) scheduleSlotInfo(slot store.ScheduleSlot) ScheduleSlotInfo {
	info := ScheduleSlotInfo{
		LiveSourceID: string(slot.MediaID),
		Start:        slot.Start.UTC().Format(time.RFC3339),
		End:          slot.End.UTC().Format(time.RFC3339),
		Rating:       slot.Rating,
		Withheld:     slot.Withheld,
	}
	if slot.Withheld {
		return info
	}
	info.Title = slot.Title
	info.Subtitle = slot.Subtitle
	info.Summary = slot.Summary
	if len(slot.Tags) > 0 {
		info.Tags = slot.Tags
	}
	info.ArtworkURL = h.serverArtworkURL(slot.ArtworkRef)
	return info
}

func (h *Handler) optionalScheduleSlotInfo(slot *store.ScheduleSlot) *ScheduleSlotInfo {
	if slot == nil {
		return nil
	}
	info := h.scheduleSlotInfo(*slot)
	return &info
}

// liveLibraryArgument reads and checks the libraryID argument of a live read.
// A Library the caller cannot see answers exactly as one that does not exist.
func (h *Handler) liveLibraryArgument(ctx context.Context, scope auth.Scope, req request) (store.LibraryID, error) {
	libraryID := store.LibraryID(trimmedVariable(req, "libraryID"))
	if libraryID == "" {
		return "", clientError("libraryID is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, libraryID)
	if err != nil {
		return "", err
	}
	if !visible {
		return "", clientError("unknown library")
	}
	return libraryID, nil
}

// liveTimeArgument parses an optional RFC 3339 instant argument; the zero time
// when absent.
func liveTimeArgument(req request, name string) (time.Time, error) {
	value, present := req.Variables[name]
	if !present || value == nil {
		return time.Time{}, nil
	}
	raw, ok := value.(string)
	if !ok {
		return time.Time{}, clientError("live times must be RFC 3339 times")
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, clientError("live times must be RFC 3339 times")
	}
	return at.UTC(), nil
}

// liveSources returns a live Library's lineup in display order with each Live
// Source's now and next Schedule Slots at the optional `at` instant (default
// now). The caller's Library filter and certification ceiling apply as on
// every browse read.
func (h *Handler) liveSources(ctx context.Context, scope auth.Scope, req request) ([]LiveSourceInfo, error) {
	libraryID, err := h.liveLibraryArgument(ctx, scope, req)
	if err != nil {
		return nil, err
	}
	at, err := liveTimeArgument(req, "at")
	if err != nil {
		return nil, err
	}
	if at.IsZero() {
		at = h.now().UTC()
	}
	filter := scope.LibraryFilter()
	sources, err := h.store.LiveSources(ctx, filter, libraryID)
	if err != nil {
		return nil, err
	}
	nowNext, err := h.store.LiveNowNext(ctx, filter, libraryID, at)
	if err != nil {
		return nil, err
	}
	byID := make(map[store.MediaID]store.LiveNowNext, len(nowNext))
	for _, entry := range nowNext {
		byID[entry.MediaID] = entry
	}
	infos := make([]LiveSourceInfo, 0, len(sources))
	for _, src := range sources {
		entry := byID[src.MediaID]
		infos = append(infos, LiveSourceInfo{
			ID:         string(src.MediaID),
			LibraryID:  string(src.LibraryID),
			Number:     src.Number,
			Title:      src.Title,
			ArtworkURL: h.serverArtworkURL(src.ArtworkRef),
			Locked:     src.Locked,
			Now:        h.optionalScheduleSlotInfo(entry.Now),
			Next:       h.optionalScheduleSlotInfo(entry.Next),
		})
	}
	return infos, nil
}

// liveSchedule returns the Schedule Slots of a live Library that overlap
// [from, to), ordered by start and then Live Source, optionally narrowed to
// the listed Live Sources. The span may be at most the rolling guide window
// and the result at most `limit` slots (default 1000, at most 5000).
func (h *Handler) liveSchedule(ctx context.Context, scope auth.Scope, req request) (LiveScheduleInfo, error) {
	libraryID, err := h.liveLibraryArgument(ctx, scope, req)
	if err != nil {
		return LiveScheduleInfo{}, err
	}
	from, err := liveTimeArgument(req, "from")
	if err != nil {
		return LiveScheduleInfo{}, err
	}
	to, err := liveTimeArgument(req, "to")
	if err != nil {
		return LiveScheduleInfo{}, err
	}
	if from.IsZero() || to.IsZero() {
		return LiveScheduleInfo{}, clientError("from and to are required")
	}
	if !to.After(from) || to.Sub(from) > livesource.MaxWindow {
		return LiveScheduleInfo{}, clientError("the schedule window must end after it starts and span at most the guide window")
	}
	limit := boundedIntVar(req, "limit", liveScheduleDefaultLimit, liveScheduleMaxLimit)
	var only map[store.MediaID]bool
	if ids := stringSliceVar(req, "liveSourceIDs"); ids != nil {
		only = make(map[store.MediaID]bool, len(ids))
		for _, id := range ids {
			only[store.MediaID(id)] = true
		}
	}
	slots, err := h.store.ScheduleSlots(ctx, scope.LibraryFilter(), libraryID, from, to)
	if err != nil {
		return LiveScheduleInfo{}, err
	}
	out := LiveScheduleInfo{
		From:  from.Format(time.RFC3339),
		To:    to.Format(time.RFC3339),
		Slots: []ScheduleSlotInfo{},
	}
	for _, slot := range slots {
		if only != nil && !only[slot.MediaID] {
			continue
		}
		if len(out.Slots) == limit {
			out.Truncated = true
			break
		}
		out.Slots = append(out.Slots, h.scheduleSlotInfo(slot))
	}
	return out, nil
}
