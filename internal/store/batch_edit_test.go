package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// feature:batch-edit — per-item batch edit (NEW-AM11): preview writes nothing,
// apply lands each value at the manual tier, one bad row fails alone.

var batchTestFilter = LibraryFilter{Revealed: true, AllLibraries: true}

func batchTestTypes(context.Context, LibraryID) (map[string]EntityFieldType, error) {
	return map[string]EntityFieldType{"artist": EntityFieldText, "plays": EntityFieldNumber}, nil
}

func importBatchMedia(t *testing.T, st *Store, n int) []Media {
	t.Helper()
	out := make([]Media, 0, n)
	for i := range n {
		m, _, err := st.ImportMediaFile(context.Background(), ImportMediaFile{
			LibraryID: "library-local", Path: fmt.Sprintf("/media/batch-%d.mp4", i), Title: fmt.Sprintf("orig-%d", i),
			Container: "mp4", Codec: "h264", ContentFingerprint: fmt.Sprintf("fp-batch-%d", i),
		})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func TestBatchEditPreviewWritesNothing(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	media := importBatchMedia(t, st, 100)
	var items []BatchEditItem
	for i, m := range media {
		items = append(items,
			BatchEditItem{MediaID: m.ID, Name: "title", Value: fmt.Sprintf("Song %d", i)},
			BatchEditItem{MediaID: m.ID, Name: "artist", Value: fmt.Sprintf("Artist %d", i)})
	}
	count := func() (n int) {
		t.Helper()
		if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_field_provenance`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	diffs, err := st.BatchEditPreview(ctx, items, batchTestFilter, batchTestTypes)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 200 {
		t.Fatalf("diffs = %d, want 200", len(diffs))
	}
	for i, d := range diffs {
		if d.Error != "" || d.New != items[i].Value {
			t.Fatalf("diff %d = %#v", i, d)
		}
	}
	if diffs[0].Old != "orig-0" || diffs[0].Title != "orig-0" {
		t.Fatalf("title diff = %#v, want old orig-0", diffs[0])
	}
	got, err := st.Media(ctx, media[0].ID, batchTestFilter)
	if err != nil || got.Title != "orig-0" {
		t.Fatalf("title after preview = %q, %v", got.Title, err)
	}
	if fields := fieldByName(t, st, media[0].ID); len(fields) != 0 {
		t.Fatalf("fields after preview = %#v, want none", fields)
	}
	if after := count(); after != before {
		t.Fatalf("provenance rows %d -> %d, preview must write nothing", before, after)
	}
}

func TestBatchEditApplyLandsAtManualTierAndSurvivesRescan(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	media := importBatchMedia(t, st, 3)
	items := []BatchEditItem{
		{MediaID: media[0].ID, Name: "title", Value: "Manual Title"},
		{MediaID: media[0].ID, Name: "artist", Value: "Manual Artist"},
		{MediaID: media[1].ID, Name: "plays", Value: "7"},
		{MediaID: media[2].ID, Name: "year", Value: "1999"},
	}
	results, err := st.BatchEditApply(ctx, items, batchTestFilter, batchTestTypes)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		if !r.OK {
			t.Fatalf("result %d = %#v", i, r)
		}
	}
	if src := provenanceSource(t, st, media[0].ID, "artist"); src != "manual" {
		t.Fatalf("artist provenance = %q, want manual", src)
	}
	// A scan-tier rewrite (rescan) must not displace the manual values.
	if err := st.UpsertMediaFieldsWithSource(ctx, media[0].ID,
		[]MediaField{{Name: "artist", Type: EntityFieldText, Text: "Scanned"}}, MutationSourceScan); err != nil {
		t.Fatal(err)
	}
	title := "Scanned Title"
	if err := st.UpdateMediaMetadata(ctx, media[0].ID, MediaMetadata{Title: &title, Source: MutationSourceScan}); err != nil {
		t.Fatal(err)
	}
	if got := fieldByName(t, st, media[0].ID)["artist"].Text; got != "Manual Artist" {
		t.Fatalf("artist after rescan = %q", got)
	}
	m, err := st.Media(ctx, media[0].ID, batchTestFilter)
	if err != nil || m.Title != "Manual Title" {
		t.Fatalf("title after rescan = %q, %v", m.Title, err)
	}
	if got := fieldByName(t, st, media[1].ID)["plays"].Number; got != 7 {
		t.Fatalf("plays = %v", got)
	}
	if y, _ := st.Media(ctx, media[2].ID, batchTestFilter); y.Year != 1999 {
		t.Fatalf("year = %d", y.Year)
	}
}

func TestBatchEditInvalidRowFailsOnlyThatRow(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	media := importBatchMedia(t, st, 2)
	items := []BatchEditItem{
		{MediaID: media[0].ID, Name: "artist", Value: "Fine"},
		{MediaID: media[0].ID, Name: "nonsense", Value: "x"},
		{MediaID: media[1].ID, Name: "plays", Value: "many"},
		{MediaID: media[1].ID, Name: "title", Value: "   "},
		{MediaID: media[1].ID, Name: "year", Value: "12345"},
		{MediaID: "no-such-media", Name: "artist", Value: "x"},
		{MediaID: media[1].ID, Name: "artist", Value: "Also Fine"},
	}
	results, err := st.BatchEditApply(ctx, items, batchTestFilter, batchTestTypes)
	if err != nil {
		t.Fatal(err)
	}
	wantOK := []bool{true, false, false, false, false, false, true}
	for i, r := range results {
		if r.OK != wantOK[i] || (!r.OK && r.Error == "") {
			t.Fatalf("result %d = %#v, want ok=%v", i, r, wantOK[i])
		}
	}
	if got := fieldByName(t, st, media[1].ID)["artist"].Text; got != "Also Fine" {
		t.Fatalf("artist = %q", got)
	}
	if m, _ := st.Media(ctx, media[1].ID, batchTestFilter); m.Title != "orig-1" {
		t.Fatalf("title = %q, want untouched", m.Title)
	}
}

func TestBatchEditScopeAndBound(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	hidden := LibraryFilter{AllLibraries: true}
	items := []BatchEditItem{{MediaID: "media-archive", Name: "title", Value: "x"}}
	results, err := st.BatchEditApply(ctx, items, hidden, nil)
	if err != nil {
		t.Fatal(err)
	}
	if results[0].OK || results[0].Error != errBatchEditNotFound.Error() {
		t.Fatalf("hidden media result = %#v, want not found", results[0])
	}
	diffs, err := st.BatchEditPreview(ctx, items, hidden, nil)
	if err != nil || diffs[0].Error != errBatchEditNotFound.Error() || diffs[0].Title != "" {
		t.Fatalf("hidden preview = %#v, %v", diffs, err)
	}
	big := make([]BatchEditItem, MaxBatchEditItems+1)
	if _, err := st.BatchEditApply(ctx, big, batchTestFilter, nil); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("oversize err = %v", err)
	}
}

func TestBatchEditPreviewMatchesApplyForSortTitle(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	media := importBatchMedia(t, st, 1)
	set := []BatchEditItem{{MediaID: media[0].ID, Name: "sortTitle", Value: "Zed"}}
	if results, err := st.BatchEditApply(ctx, set, batchTestFilter, nil); err != nil || !results[0].OK {
		t.Fatalf("seed sort title = %#v, %v", results, err)
	}
	items := []BatchEditItem{{MediaID: media[0].ID, Name: "sortTitle", Value: "  Pad  "}}
	diffs, err := st.BatchEditPreview(ctx, items, batchTestFilter, nil)
	if err != nil || diffs[0].Error != "" {
		t.Fatalf("preview = %#v, %v", diffs, err)
	}
	if diffs[0].Old != "Zed" {
		t.Fatalf("preview old = %q, want the stored sort title Zed", diffs[0].Old)
	}
	if results, err := st.BatchEditApply(ctx, items, batchTestFilter, nil); err != nil || !results[0].OK {
		t.Fatalf("apply = %#v, %v", results, err)
	}
	got, err := st.MediaSortTitle(ctx, media[0].ID, batchTestFilter)
	if err != nil || got != diffs[0].New {
		t.Fatalf("applied sort title = %q, %v; preview promised %q", got, err, diffs[0].New)
	}
}

func TestBatchEditPreviewResolvesFieldTypesOutsideStoreLock(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	media := importBatchMedia(t, st, 1)
	types := func(ctx context.Context, id LibraryID) (map[string]EntityFieldType, error) {
		// A resolver reads the store (LibraryPluginID); a nested read lock
		// deadlocks once a writer queues between the two.
		if !st.mu.TryLock() {
			t.Error("field types resolved while the store lock is held")
		} else {
			st.mu.Unlock()
		}
		return batchTestTypes(ctx, id)
	}
	items := []BatchEditItem{{MediaID: media[0].ID, Name: "artist", Value: "A"}}
	if diffs, err := st.BatchEditPreview(ctx, items, batchTestFilter, types); err != nil || diffs[0].Error != "" {
		t.Fatalf("preview = %#v, %v", diffs, err)
	}
	if results, err := st.BatchEditApply(ctx, items, batchTestFilter, types); err != nil || !results[0].OK {
		t.Fatalf("apply = %#v, %v", results, err)
	}
}

func TestBatchEditHonoursLiveWriteScope(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	media := importBatchMedia(t, st, 1)
	// The manager Profile loses the Library after its scope was issued.
	if _, err := st.SetProfileLibraries(ctx, "profile-default", []LibraryID{"library-archive"}); err != nil {
		t.Fatal(err)
	}
	filter := batchTestFilter.WithWriteScope("profile-default", "session-manager", LibraryWriteManager)
	items := []BatchEditItem{{MediaID: media[0].ID, Name: "title", Value: "Leaked"}}
	diffs, err := st.BatchEditPreview(ctx, items, filter, nil)
	if err != nil || diffs[0].Error != errBatchEditNotFound.Error() {
		t.Fatalf("preview = %#v, %v; want not found", diffs, err)
	}
	results, err := st.BatchEditApply(ctx, items, filter, nil)
	if err != nil || results[0].OK || results[0].Error != errBatchEditNotFound.Error() {
		t.Fatalf("apply = %#v, %v; want not found", results, err)
	}
	got, err := st.Media(ctx, media[0].ID, batchTestFilter)
	if err != nil || got.Title != "orig-0" {
		t.Fatalf("title = %q, %v; the revoked Library must not be written", got.Title, err)
	}
}
