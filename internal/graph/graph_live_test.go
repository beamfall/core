package graph

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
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

type liveSourcePageWire struct {
	At    string `json:"at"`
	Items []struct {
		ID     string        `json:"id"`
		Number string        `json:"number"`
		Now    *liveSlotWire `json:"now"`
		Next   *liveSlotWire `json:"next"`
	} `json:"items"`
	Truncated   bool   `json:"truncated"`
	NextCursor  string `json:"nextCursor"`
	Version     string `json:"version"`
	NotModified bool   `json:"notModified"`
}

const liveSourcePageQuery = "query ($libraryID: String!, $at: String, $limit: Int, $cursor: String, $ifVersion: String) { liveSourcePage(libraryID: $libraryID, at: $at, limit: $limit, cursor: $cursor, ifVersion: $ifVersion) { at items { id number now " + liveSlotSelection + " next " + liveSlotSelection + " } truncated nextCursor version notModified } }"
const liveSchedulePageQuery = "query ($libraryID: String!, $from: String!, $to: String!, $ids: [String!], $limit: Int, $cursor: String, $ifVersion: String) { liveSchedulePage(libraryID: $libraryID, from: $from, to: $to, liveSourceIDs: $ids, limit: $limit, cursor: $cursor, ifVersion: $ifVersion) { from to slots " + liveSlotSelection + " truncated nextCursor version notModified } }"

func liveGraphScope(libraryID string) auth.Scope {
	return auth.Scope{ProfileID: "profile-default", LibraryIDs: []store.LibraryID{store.LibraryID(libraryID)}}
}

func TestLiveSourcePageContinuesAndRevalidates(t *testing.T) {
	// Not parallel: live page work has a wall-clock limit that a loaded machine can miss.
	// feature:live-source-seam
	_, h, libraryID := newLiveGraphFixture(t)
	vars := map[string]any{"libraryID": libraryID, "at": liveGraphNow.Format(time.RFC3339), "limit": 1}
	var first liveSourcePageWire
	execGraph(t, h, authorizeViewer, liveSourcePageQuery, vars, "liveSourcePage", &first)
	if first.At != liveGraphNow.Format(time.RFC3339Nano) || len(first.Items) != 1 || first.Items[0].Number != "2" || !first.Truncated || first.NextCursor == "" || first.Version == "" {
		t.Fatalf("first page = %+v", first)
	}
	if first.Items[0].Now == nil || first.Items[0].Now.Title != "Morning" || first.Items[0].Next == nil || first.Items[0].Next.Title != "Noon" {
		t.Fatalf("first page now/next = %+v", first.Items[0])
	}

	secondVars := map[string]any{"libraryID": libraryID, "at": liveGraphNow.Format(time.RFC3339), "limit": 1, "cursor": first.NextCursor}
	var second liveSourcePageWire
	execGraph(t, h, authorizeViewer, liveSourcePageQuery, secondVars, "liveSourcePage", &second)
	if len(second.Items) != 1 || second.Items[0].Number != "10" || second.Truncated || second.NextCursor != "" {
		t.Fatalf("second page = %+v", second)
	}

	vars["ifVersion"] = first.Version
	var unchanged liveSourcePageWire
	execGraph(t, h, authorizeViewer, liveSourcePageQuery, vars, "liveSourcePage", &unchanged)
	if !unchanged.NotModified || len(unchanged.Items) != 0 || unchanged.Version != first.Version || unchanged.NextCursor != "" {
		t.Fatalf("not-modified page = %+v", unchanged)
	}
}

func TestLiveSourcePageCursorFailsClosed(t *testing.T) {
	// Not parallel: live page work has a wall-clock limit that a loaded machine can miss.
	// feature:live-source-seam
	st, h, libraryID := newLiveGraphFixture(t)
	vars := map[string]any{"libraryID": libraryID, "at": liveGraphNow.Format(time.RFC3339), "limit": 1}
	var first liveSourcePageWire
	execGraph(t, h, authorizeViewer, liveSourcePageQuery, vars, "liveSourcePage", &first)

	firstByte := byte('A')
	if first.NextCursor[0] == firstByte {
		firstByte = 'B'
	}
	forged := string(firstByte) + first.NextCursor[1:]
	badVars := map[string]any{"libraryID": libraryID, "at": liveGraphNow.Format(time.RFC3339), "limit": 1, "cursor": forged}
	if resp := postGraphJSON(t, h, authorizeViewer, liveSourcePageQuery, badVars); len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0].Message, "invalid or stale") {
		t.Fatalf("forged cursor errors = %+v", resp.Errors)
	}

	if _, err := st.SetProfileLibraries(t.Context(), "profile-managed", []store.LibraryID{store.LibraryID(libraryID)}); err != nil {
		t.Fatal(err)
	}
	badVars["cursor"] = first.NextCursor
	if resp := postGraphJSON(t, h, authorizeManaged, liveSourcePageQuery, badVars); len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0].Message, "invalid or stale") {
		t.Fatalf("cross-profile cursor errors = %+v", resp.Errors)
	}
	other, err := st.CreateLibrary(t.Context(), "Other live", false, liveGraphPlugin, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceLiveLineup(t.Context(), other.ID, []livesource.Source{{Key: "other", Number: "1", Title: "Other", Locator: "tuner-b/1"}}, nil, livesource.RollingWindow(liveGraphNow)); err != nil {
		t.Fatal(err)
	}
	crossLibrary := map[string]any{"libraryID": string(other.ID), "at": liveGraphNow.Format(time.RFC3339), "limit": 1, "cursor": first.NextCursor}
	if resp := postGraphJSON(t, h, authorizeViewer, liveSourcePageQuery, crossLibrary); len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0].Message, "invalid or stale") {
		t.Fatalf("cross-library cursor errors = %+v", resp.Errors)
	}

	sources := []livesource.Source{{Key: "replacement", Number: "3", Title: "Three", Locator: "tuner-a/3"}}
	if _, err := st.ReplaceLiveLineup(t.Context(), store.LibraryID(libraryID), sources, nil, livesource.RollingWindow(liveGraphNow)); err != nil {
		t.Fatal(err)
	}
	if resp := postGraphJSON(t, h, authorizeViewer, liveSourcePageQuery, badVars); len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0].Message, "invalid or stale") {
		t.Fatalf("stale cursor errors = %+v", resp.Errors)
	}

	expired, err := h.encodeLiveCursor(livePageCursor{Kind: "lineup", Scope: "scope", Query: "query", Generation: 1, Expires: liveGraphNow.Add(-time.Second).Unix(), MediaID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.decodeLiveCursor(expired, "lineup", "scope", "query", 1); err == nil {
		t.Fatal("expired cursor accepted")
	}
	short, err := h.encodeLiveCursor(livePageCursor{Kind: "lineup", Scope: "scope", Query: "query", Generation: 1, Expires: liveGraphNow.Add(time.Minute).Unix(), Position: 1, MediaID: "m", Seen: 1})
	if err != nil {
		t.Fatal(err)
	}
	deep, err := h.encodeLiveCursor(livePageCursor{Kind: "lineup", Scope: "scope", Query: "query", Generation: 1, Expires: liveGraphNow.Add(time.Minute).Unix(), Position: 4999, MediaID: "media-longer", Seen: 4999})
	if err != nil {
		t.Fatal(err)
	}
	if len(short) != len(deep) {
		t.Fatalf("cursor lengths leak page depth: %d vs %d", len(short), len(deep))
	}
}

func TestLiveSourceIDsArgumentDeduplicatesInStableOrder(t *testing.T) {
	t.Parallel()
	ids, err := liveSourceIDsArgument(request{Variables: map[string]any{"liveSourceIDs": []any{" source-b ", "source-a", "source-b"}}})
	if err != nil || len(ids) != 2 || ids[0] != "source-a" || ids[1] != "source-b" {
		t.Fatalf("ids = %v, err %v", ids, err)
	}
}

func TestAcquireLivePageHonorsCancellation(t *testing.T) {
	t.Parallel()
	h := &Handler{livePageSlots: make(chan struct{}, 1)}
	h.livePageSlots <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.acquireLivePage(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("acquire err = %v, want context.Canceled", err)
	}
}

func TestLivePageResolversAcquireBoundBeforeLibraryLookup(t *testing.T) {
	h := &Handler{livePageSlots: make(chan struct{}, 1)}
	h.livePageSlots <- struct{}{}
	scope := auth.Scope{AllLibraries: true}
	for _, resolve := range []func(context.Context) error{
		func(ctx context.Context) error {
			_, err := h.liveSourcePage(ctx, scope, request{Variables: map[string]any{"libraryID": "unknown"}})
			return err
		},
		func(ctx context.Context) error {
			_, err := h.liveSchedulePage(ctx, scope, request{Variables: map[string]any{"libraryID": "unknown"}})
			return err
		},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		err := resolve(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("resolver bypassed saturated page bound: %v", err)
		}
	}
}

func TestLiveScopeHashCanonicalizesPolicySlices(t *testing.T) {
	t.Parallel()
	h := &Handler{}
	a := auth.Scope{
		ProfileID: "profile", LibraryIDs: []store.LibraryID{"library-b", "library-a"},
		GrantedMediaIDs: []store.MediaID{"media-b", "media-a"},
		Certification: []store.CertificationConstraint{
			{PluginID: "plugin-b", Allowed: []string{"R", "PG"}, Locked: true},
			{PluginID: "plugin-a", Allowed: []string{"M", "G"}, AllowUnrated: true},
		},
	}
	b := a
	b.LibraryIDs = []store.LibraryID{"library-a", "library-b"}
	b.GrantedMediaIDs = []store.MediaID{"media-a", "media-b"}
	b.Certification = []store.CertificationConstraint{
		{PluginID: "plugin-a", Allowed: []string{"G", "M"}, AllowUnrated: true},
		{PluginID: "plugin-b", Allowed: []string{"PG", "R"}, Locked: true},
	}
	if h.liveScopeHash(a) != h.liveScopeHash(b) {
		t.Fatal("semantically identical policy order changed live scope hash")
	}
}

func TestLivePageAccumulationCapsFailClosed(t *testing.T) {
	// Not parallel: live page work has a wall-clock limit that a loaded machine can miss.
	st, h, libraryID := newLiveGraphFixture(t)
	scope := liveGraphScope(libraryID)
	generation, visible, err := st.LiveLineupGeneration(t.Context(), scope.LibraryFilter(), store.LibraryID(libraryID))
	if err != nil || !visible {
		t.Fatalf("generation = %d, visible %v, err %v", generation, visible, err)
	}
	at := liveGraphNow.Format(time.RFC3339Nano)
	scopeHash := h.liveScopeHash(scope)
	lineupQuery := liveQueryHash("lineup-v1", libraryID, at, "1")
	lineupCursor, err := h.encodeLiveCursor(livePageCursor{Kind: "lineup", Scope: scopeHash, Query: lineupQuery, Generation: generation, Expires: liveGraphNow.Add(time.Minute).Unix(), Seen: liveSourceMaxAccumulated, Position: 1, MediaID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.liveSourcePage(t.Context(), scope, request{Variables: map[string]any{"libraryID": libraryID, "at": at, "limit": 1, "cursor": lineupCursor}})
	if err == nil || !strings.Contains(err.Error(), "accumulation limit") {
		t.Fatalf("lineup cap error = %v", err)
	}

	from := liveGraphNow.Add(-2 * time.Hour)
	to := liveGraphNow.Add(4 * time.Hour)
	scheduleQuery := liveQueryHash("schedule-v1", libraryID, from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano), "*", "1")
	scheduleCursor, err := h.encodeLiveCursor(livePageCursor{Kind: "schedule", Scope: scopeHash, Query: scheduleQuery, Generation: generation, Expires: liveGraphNow.Add(time.Minute).Unix(), Seen: liveScheduleMaxAccumulated, StartMS: from.UnixMilli(), MediaID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.liveSchedulePage(t.Context(), scope, request{Variables: map[string]any{"libraryID": libraryID, "from": from.Format(time.RFC3339Nano), "to": to.Format(time.RFC3339Nano), "limit": 1, "cursor": scheduleCursor}})
	if err == nil || !strings.Contains(err.Error(), "accumulation limit") {
		t.Fatalf("schedule cap error = %v", err)
	}
}

func TestLiveSchedulePageScopesVisibleSourcesAndContinues(t *testing.T) {
	// Not parallel: live page work has a wall-clock limit that a loaded machine can miss.
	// feature:live-source-seam
	_, h, libraryID := newLiveGraphFixture(t)
	var lineup liveSourcePageWire
	execGraph(t, h, authorizeViewer, liveSourcePageQuery,
		map[string]any{"libraryID": libraryID, "at": liveGraphNow.Format(time.RFC3339), "limit": 2}, "liveSourcePage", &lineup)
	if len(lineup.Items) != 2 {
		t.Fatalf("lineup = %+v", lineup)
	}
	vars := map[string]any{
		"libraryID": libraryID, "from": "2026-11-30T10:00:00Z", "to": "2026-11-30T16:00:00Z",
		"ids": []string{lineup.Items[0].ID}, "limit": 1,
	}
	var first struct {
		Slots      []liveSlotWire `json:"slots"`
		Truncated  bool           `json:"truncated"`
		NextCursor string         `json:"nextCursor"`
		Version    string         `json:"version"`
	}
	execGraph(t, h, authorizeViewer, liveSchedulePageQuery, vars, "liveSchedulePage", &first)
	if len(first.Slots) != 1 || first.Slots[0].LiveSourceID != lineup.Items[0].ID || !first.Truncated || first.NextCursor == "" {
		t.Fatalf("first schedule page = %+v", first)
	}
	vars["cursor"] = first.NextCursor
	var second struct {
		Slots      []liveSlotWire `json:"slots"`
		Truncated  bool           `json:"truncated"`
		NextCursor string         `json:"nextCursor"`
	}
	execGraph(t, h, authorizeViewer, liveSchedulePageQuery, vars, "liveSchedulePage", &second)
	if len(second.Slots) != 1 || second.Slots[0].LiveSourceID != lineup.Items[0].ID {
		t.Fatalf("second schedule page = %+v", second)
	}

	tooMany := make([]string, liveSchedulePageMaxIDs+1)
	for i := range tooMany {
		tooMany[i] = "media-" + strings.Repeat("x", i%3+1)
	}
	vars["cursor"] = nil
	vars["ids"] = tooMany
	if resp := postGraphJSON(t, h, authorizeViewer, liveSchedulePageQuery, vars); len(resp.Errors) != 1 {
		t.Fatalf("oversized source set errors = %+v", resp.Errors)
	}
	vars["ids"] = []string{}
	var empty struct {
		Slots []liveSlotWire `json:"slots"`
	}
	execGraph(t, h, authorizeViewer, liveSchedulePageQuery, vars, "liveSchedulePage", &empty)
	if len(empty.Slots) != 0 {
		t.Fatalf("explicit empty visible window returned %+v", empty.Slots)
	}
}

func TestLiveScheduleCursorAndVersionFailClosedAcrossScopeAndPrune(t *testing.T) {
	// Not parallel: live page work has a wall-clock limit that a loaded machine can miss.
	st, h, libraryID := newLiveGraphFixture(t)
	vars := map[string]any{
		"libraryID": libraryID, "from": "2026-11-30T10:00:00Z", "to": "2026-11-30T16:00:00Z", "limit": 1,
	}
	var first struct {
		Slots       []liveSlotWire `json:"slots"`
		NextCursor  string         `json:"nextCursor"`
		Version     string         `json:"version"`
		NotModified bool           `json:"notModified"`
	}
	execGraph(t, h, authorizeViewer, liveSchedulePageQuery, vars, "liveSchedulePage", &first)
	if len(first.Slots) != 1 || first.NextCursor == "" || first.Version == "" {
		t.Fatalf("first schedule page = %+v", first)
	}
	forged := "A" + first.NextCursor[1:]
	if first.NextCursor[0] == 'A' {
		forged = "B" + first.NextCursor[1:]
	}
	vars["cursor"] = forged
	if resp := postGraphJSON(t, h, authorizeViewer, liveSchedulePageQuery, vars); len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0].Message, "invalid or stale") {
		t.Fatalf("forged schedule cursor errors = %+v", resp.Errors)
	}

	if _, err := st.SetProfileLibraries(t.Context(), "profile-managed", []store.LibraryID{store.LibraryID(libraryID)}); err != nil {
		t.Fatal(err)
	}
	vars["cursor"] = first.NextCursor
	if resp := postGraphJSON(t, h, authorizeManaged, liveSchedulePageQuery, vars); len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0].Message, "invalid or stale") {
		t.Fatalf("cross-profile schedule cursor errors = %+v", resp.Errors)
	}
	delete(vars, "cursor")
	vars["ifVersion"] = first.Version
	var changedScope struct {
		NotModified bool `json:"notModified"`
	}
	execGraph(t, h, authorizeManaged, liveSchedulePageQuery, vars, "liveSchedulePage", &changedScope)
	if changedScope.NotModified {
		t.Fatal("version from another authorization scope suppressed the schedule page")
	}

	delete(vars, "ifVersion")
	vars["cursor"] = first.NextCursor
	if _, err := st.PruneScheduleSlots(t.Context(), liveGraphNow.Add(livesource.KeepBehind+2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if resp := postGraphJSON(t, h, authorizeViewer, liveSchedulePageQuery, vars); len(resp.Errors) != 1 || !strings.Contains(resp.Errors[0].Message, "invalid or stale") {
		t.Fatalf("post-prune schedule cursor errors = %+v", resp.Errors)
	}
	delete(vars, "cursor")
	vars["ifVersion"] = first.Version
	var pruned struct {
		NotModified bool `json:"notModified"`
	}
	execGraph(t, h, authorizeViewer, liveSchedulePageQuery, vars, "liveSchedulePage", &pruned)
	if pruned.NotModified {
		t.Fatal("pre-prune version suppressed the changed schedule page")
	}
}

func TestLiveSourcePageByteBudgetContinues(t *testing.T) {
	// Not parallel: live page work has a wall-clock limit that a loaded machine can miss.
	st, h, libraryID := newLiveGraphFixture(t)
	sources := make([]livesource.Source, liveSourcePageMaxLimit)
	for i := range sources {
		sources[i] = livesource.Source{
			Key: "large-" + strconv.Itoa(i), Number: strconv.Itoa(i),
			Title:   strings.Repeat(string(rune('a'+i%26)), 1800),
			Locator: "tuner/" + strconv.Itoa(i), ArtworkRef: "/art/" + strings.Repeat("x", 1800),
		}
	}
	if _, err := st.ReplaceLiveLineup(t.Context(), store.LibraryID(libraryID), sources, nil, livesource.RollingWindow(liveGraphNow)); err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"libraryID": libraryID, "at": liveGraphNow.Format(time.RFC3339), "limit": liveSourcePageMaxLimit}
	var first liveSourcePageWire
	execGraph(t, h, authorizeViewer, liveSourcePageQuery, vars, "liveSourcePage", &first)
	if len(first.Items) == 0 || len(first.Items) >= liveSourcePageMaxLimit || !first.Truncated || first.NextCursor == "" {
		t.Fatalf("byte-bounded first page has %d items, truncated %v, cursor %t", len(first.Items), first.Truncated, first.NextCursor != "")
	}
	vars["cursor"] = first.NextCursor
	var second liveSourcePageWire
	execGraph(t, h, authorizeViewer, liveSourcePageQuery, vars, "liveSourcePage", &second)
	if len(second.Items) == 0 || second.Items[0].ID == first.Items[len(first.Items)-1].ID {
		t.Fatalf("byte-budget continuation = %+v", second)
	}
}

type cancellingArtworkRegistrar struct {
	cancel context.CancelFunc
}

func (r cancellingArtworkRegistrar) Register(string) string {
	r.cancel()
	return "/art/cancelled"
}

func TestLiveSourcePageStopsWhenMappingIsCancelled(t *testing.T) {
	// Not parallel: live page work has a wall-clock limit that a loaded machine can miss.
	st, h, libraryID := newLiveGraphFixture(t)
	sources := []livesource.Source{
		{Key: "one", Number: "1", Title: "One", Locator: "tuner/1", ArtworkRef: "https://images.invalid/one"},
		{Key: "two", Number: "2", Title: "Two", Locator: "tuner/2", ArtworkRef: "https://images.invalid/two"},
	}
	if _, err := st.ReplaceLiveLineup(t.Context(), store.LibraryID(libraryID), sources, nil, livesource.RollingWindow(liveGraphNow)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	h.remoteArtwork = cancellingArtworkRegistrar{cancel: cancel}
	_, err := h.liveSourcePage(ctx, liveGraphScope(libraryID), request{Variables: map[string]any{
		"libraryID": libraryID, "at": liveGraphNow.Format(time.RFC3339), "limit": 2,
	}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mapping cancellation error = %v", err)
	}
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
