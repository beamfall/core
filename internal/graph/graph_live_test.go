package graph

import (
	"testing"
	"time"

	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

const liveGraphPlugin = "live-plugin"

var liveGraphNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// newLiveGraphFixture creates a live Library visible to the default Profile,
// with two Live Sources and four Schedule Slots around liveGraphNow.
func newLiveGraphFixture(t *testing.T) (*store.Store, *Handler, string) {
	t.Helper()
	st := storetest.Open(t)
	library, err := st.CreateLibrary(t.Context(), "Live", false, liveGraphPlugin, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	at := func(h int) time.Time { return liveGraphNow.Add(time.Duration(h) * time.Hour) }
	sources := []livesource.Source{
		{Key: "k10", Number: "10", Title: "Ten", Locator: "tuner-a/10", MaxTunes: 2},
		{Key: "k2", Number: "2", Title: "Two", Locator: "tuner-a/2"},
	}
	slots := []livesource.Slot{
		{SourceKey: "k2", Start: at(-1), End: at(1), Title: "Morning", Tags: []string{"news"}, Rating: "TV-G"},
		{SourceKey: "k2", Start: at(1), End: at(2), Title: "Noon", Rating: "TV-MA", Summary: "late"},
		{SourceKey: "k2", Start: at(2), End: at(3), Title: "Later", Rating: "TV-G"},
		{SourceKey: "k10", Start: at(3), End: at(4), Title: "Evening", Rating: "TV-G"},
	}
	if _, err := st.ReplaceLiveLineup(t.Context(), library.ID, sources, slots, livesource.RollingWindow(liveGraphNow)); err != nil {
		t.Fatalf("ReplaceLiveLineup: %v", err)
	}
	h := newTestHandlerWithStore(st)
	h.nowFunc = func() time.Time { return liveGraphNow }
	return st, h, string(library.ID)
}

type liveSlotWire struct {
	LiveSourceID string   `json:"liveSourceID"`
	Start        string   `json:"start"`
	End          string   `json:"end"`
	Title        string   `json:"title"`
	Summary      string   `json:"summary"`
	Tags         []string `json:"tags"`
	Rating       string   `json:"rating"`
	Withheld     bool     `json:"withheld"`
}

const liveSlotSelection = "{ liveSourceID start end title summary tags rating withheld }"

func TestLiveSourcesReadsLineupWithNowNext(t *testing.T) {
	// feature:live-source-seam
	_, h, libraryID := newLiveGraphFixture(t)
	var sources []struct {
		ID        string        `json:"id"`
		LibraryID string        `json:"libraryID"`
		Number    string        `json:"number"`
		Title     string        `json:"title"`
		Now       *liveSlotWire `json:"now"`
		Next      *liveSlotWire `json:"next"`
	}
	execGraph(t, h, authorizeViewer,
		"query ($libraryID: String!) { liveSources(libraryID: $libraryID) { id libraryID number title now "+liveSlotSelection+" next "+liveSlotSelection+" } }",
		map[string]any{"libraryID": libraryID}, "liveSources", &sources)
	if len(sources) != 2 || sources[0].Number != "2" || sources[1].Number != "10" {
		t.Fatalf("lineup = %+v, want channel 2 then 10", sources)
	}
	two := sources[0]
	if two.LibraryID != libraryID || two.Now == nil || two.Now.Title != "Morning" || two.Next == nil || two.Next.Title != "Noon" {
		t.Fatalf("channel 2 = %+v", two)
	}
	if two.Now.LiveSourceID != two.ID || two.Now.Start != "2026-11-30T11:00:00Z" {
		t.Fatalf("now slot = %+v", two.Now)
	}
	if sources[1].Now != nil || sources[1].Next == nil || sources[1].Next.Title != "Evening" {
		t.Fatalf("channel 10 = %+v", sources[1])
	}

	var media struct {
		ID   string `json:"id"`
		Live bool   `json:"live"`
	}
	execGraph(t, h, authorizeViewer, "query ($id: String!) { media(id: $id) { id live } }",
		map[string]any{"id": two.ID}, "media", &media)
	if !media.Live {
		t.Fatalf("media(%s).live = false, want true", two.ID)
	}
}

func TestLiveScheduleWindowFilterAndBounds(t *testing.T) {
	// feature:live-source-seam
	_, h, libraryID := newLiveGraphFixture(t)
	const query = "query ($libraryID: String!, $from: String!, $to: String!, $ids: [String!], $limit: Int) { liveSchedule(libraryID: $libraryID, from: $from, to: $to, liveSourceIDs: $ids, limit: $limit) { from to truncated slots " + liveSlotSelection + " } }"
	type schedule struct {
		From      string         `json:"from"`
		To        string         `json:"to"`
		Truncated bool           `json:"truncated"`
		Slots     []liveSlotWire `json:"slots"`
	}
	vars := func(from, to string, extra map[string]any) map[string]any {
		out := map[string]any{"libraryID": libraryID, "from": from, "to": to}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	var all schedule
	execGraph(t, h, authorizeViewer, query, vars("2026-11-30T12:30:00Z", "2026-11-30T15:30:00Z", nil), "liveSchedule", &all)
	if len(all.Slots) != 4 || all.Truncated || all.From != "2026-11-30T12:30:00Z" {
		t.Fatalf("window = %+v, want all four overlapping slots", all)
	}
	for i := 1; i < len(all.Slots); i++ {
		if all.Slots[i].Start < all.Slots[i-1].Start {
			t.Fatalf("slots out of start order: %+v", all.Slots)
		}
	}

	var capped schedule
	execGraph(t, h, authorizeViewer, query, vars("2026-11-30T12:30:00Z", "2026-11-30T15:30:00Z", map[string]any{"limit": 2}), "liveSchedule", &capped)
	if len(capped.Slots) != 2 || !capped.Truncated {
		t.Fatalf("limited window = %+v, want two slots and truncated", capped)
	}

	evening := all.Slots[len(all.Slots)-1]
	var only schedule
	execGraph(t, h, authorizeViewer, query, vars("2026-11-30T12:30:00Z", "2026-11-30T15:30:00Z", map[string]any{"ids": []string{evening.LiveSourceID}}), "liveSchedule", &only)
	if len(only.Slots) != 1 || only.Slots[0].Title != "Evening" {
		t.Fatalf("filtered window = %+v, want only channel 10", only)
	}

	refused := []map[string]any{
		vars("2026-11-30T15:00:00Z", "2026-11-30T12:00:00Z", nil),
		vars("2026-11-30T00:00:00Z", liveGraphNow.Add(livesource.MaxWindow+time.Hour).Format(time.RFC3339), nil),
		vars("yesterday", "2026-11-30T12:00:00Z", nil),
		{"libraryID": "library-missing", "from": "2026-11-30T12:00:00Z", "to": "2026-11-30T13:00:00Z"},
	}
	for _, v := range refused {
		resp := postGraphJSON(t, h, authorizeViewer, query, v)
		if len(resp.Errors) != 1 {
			t.Fatalf("liveSchedule(%v) errors = %+v, want one refusal", v, resp.Errors)
		}
	}
}

func TestLiveScheduleWithholdsSlotsAboveTheCeiling(t *testing.T) {
	// feature:live-source-seam
	st, h, libraryID := newLiveGraphFixture(t)
	h.auth.SetCertificationScales(map[string][]string{liveGraphPlugin: {"TV-G", "TV-PG", "TV-14", "TV-MA"}})
	if _, err := st.SetProfileCertificationCeiling(t.Context(), "profile-default", store.ProfileCertificationCeiling{
		PluginID: liveGraphPlugin, Ceiling: "TV-PG", FilterVisibility: "locked",
	}); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Slots []liveSlotWire `json:"slots"`
	}
	execGraph(t, h, authorizeViewer,
		"query ($libraryID: String!, $from: String!, $to: String!) { liveSchedule(libraryID: $libraryID, from: $from, to: $to) { slots "+liveSlotSelection+" } }",
		map[string]any{"libraryID": libraryID, "from": "2026-11-30T11:00:00Z", "to": "2026-11-30T16:00:00Z"}, "liveSchedule", &out)
	if len(out.Slots) != 4 {
		t.Fatalf("slots = %+v, want all four with the guide shape kept", out.Slots)
	}
	withheld := 0
	for _, slot := range out.Slots {
		if slot.Rating == "TV-MA" {
			withheld++
			if !slot.Withheld || slot.Title != "" || slot.Summary != "" || len(slot.Tags) != 0 || slot.Start == "" {
				t.Fatalf("slot above the ceiling = %+v, want withheld with timing only", slot)
			}
			continue
		}
		if slot.Withheld || slot.Title == "" {
			t.Fatalf("slot within the ceiling = %+v, want visible", slot)
		}
	}
	if withheld != 1 {
		t.Fatalf("withheld = %d, want 1", withheld)
	}
}
