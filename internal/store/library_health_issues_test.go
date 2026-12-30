package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"
)

func TestLibraryHealthIssues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	lib, err := st.CreateLibrary(ctx, "Issue fixtures", false, "probe-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	filter := LibraryFilter{AllowedIDs: []LibraryID{lib.ID}}
	missing := seedHealthMedia(t, st, lib.ID, "No cover", "/fixtures/missing.m4b", "")
	local := seedHealthMedia(t, st, lib.ID, "Local cover", "/fixtures/local.m4b", "")
	applied := seedHealthMedia(t, st, lib.ID, "Applied cover", "/fixtures/applied.m4b", "")
	trashed := seedHealthMedia(t, st, lib.ID, "Trashed", "/fixtures/trashed.m4b", "")
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET trashed_at_ms = 1 WHERE id = ?`, trashed); err != nil {
		t.Fatal(err)
	}
	st.SetLibraryHealthArtworkProbe(func(id MediaID, slot string) bool {
		return id == local && slot == "poster"
	})
	if err := st.UpsertArtworkCandidate(ctx, applied, "poster", "https://art.example/cover.jpg", "", ""); err != nil {
		t.Fatal(err)
	}
	art, err := st.ArtworkCandidates(ctx, applied, "poster", filter)
	if err != nil || len(art) != 1 {
		t.Fatalf("cover candidate: %v, %v", art, err)
	}
	if err := st.MarkArtworkCandidateApplied(ctx, art[0].ID); err != nil {
		t.Fatal(err)
	}
	title := "Identified"
	if err := st.UpdateMediaMetadata(ctx, applied, MediaMetadata{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO entity (id, library_id, kind, title) VALUES
			('credit', ?1, 'person', 'The Author'),
			('scraped', ?1, 'person', 'Scraped Author'),
			('narrator', ?1, 'person', 'Voice Only');
	`, lib.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO entity_relation (from_entity_id, relation, to_media_id, attributes)
		VALUES
			('credit', 'credited-on', ?1, '{"role":"narrator, author"}'),
			('scraped', 'credited-on', ?1, NULL),
			('narrator', 'credited-on', ?1, '{"role":"narrator"}')
	`, missing); err != nil {
		t.Fatal(err)
	}
	refusal, err := st.QueueUnmatchedRecord(ctx, UnmatchedRecord{
		Origin: UnmatchedOriginScan, LibraryID: lib.ID, SourceHandle: "/fixtures/refused", FailureReason: "ambiguous",
	})
	if err != nil {
		t.Fatal(err)
	}
	suppressed, err := st.QueueUnmatchedRecord(ctx, UnmatchedRecord{
		Origin: UnmatchedOriginScan, LibraryID: lib.ID, SourceHandle: "/fixtures/suppressed",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SuppressUnmatched(ctx, UnmatchedSuppression{
		Scope: SuppressionScopeSourceRecord, Key: suppressed, RecordID: suppressed,
	}); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []UnmatchedRecord{
		{Origin: UnmatchedOriginScan, LibraryID: lib.ID, MediaID: missing},
		{Origin: UnmatchedOriginImport, LibraryID: lib.ID},
	} {
		if _, err := st.QueueUnmatchedRecord(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	hiddenLib, err := st.CreateLibrary(ctx, "Restricted", true, "probe-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	seedHealthMedia(t, st, hiddenLib.ID, "Hidden", "/fixtures/hidden.m4b", "")
	privateLib, err := st.CreateLibrary(ctx, "Encrypted", false, "probe-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	seedHealthMedia(t, st, privateLib.ID, "Private", "/fixtures/private.m4b", "")
	// Simulate a legacy catalog row left on the public plane for an encrypted Library.
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE library SET encrypted = 1 WHERE id = ?`, privateLib.ID); err != nil {
		t.Fatal(err)
	}
	filter.AllowedIDs = append(filter.AllowedIDs, hiddenLib.ID, privateLib.ID)

	want := map[LibraryIssueKind]int{IssueMissingCover: 1, IssueUnmatched: 2, IssueScanRefusal: 1, IssueSuspectedSplit: 0}
	for kind := range want {
		page, err := st.LibraryHealthIssues(ctx, filter, "probe-plugin", "credited-on", "author", kind, 1, 0)
		if err != nil || !maps.Equal(page.Counts, want) {
			t.Fatalf("%s page = %+v, %v, want counts %v", kind, page, err, want)
		}
		switch kind {
		case IssueMissingCover:
			if len(page.Items) != 1 || page.Items[0].ID != string(missing) || page.Items[0].Credit != "Scraped Author, The Author" {
				t.Fatalf("missing cover page: %+v", page.Items)
			}
		case IssueScanRefusal:
			if len(page.Items) != 1 || page.Items[0].ID != refusal || page.Items[0].Title != "refused" || page.Items[0].Reason != "ambiguous" {
				t.Fatalf("refusal page: %+v", page.Items)
			}
		}
	}
	var unmatched []string
	for offset := range 3 {
		page, err := st.LibraryHealthIssues(ctx, filter, "probe-plugin", "", "", IssueUnmatched, 1, offset)
		if err != nil || len(page.Items) != min(1, 2-offset) {
			t.Fatalf("unmatched page %d: %+v, %v", offset, page, err)
		}
		for _, item := range page.Items {
			unmatched = append(unmatched, item.ID)
		}
	}
	expected := []string{string(local), string(missing)}
	if !slices.Equal(unmatched, expected) {
		t.Fatalf("unmatched IDs = %v, want %v", unmatched, expected)
	}
	if resolved, err := st.ResolveUnmatchedRecord(ctx, refusal, "", time.Now()); err != nil || !resolved {
		t.Fatalf("resolve refusal: %v, %v", resolved, err)
	}
	page, err := st.LibraryHealthIssues(ctx, filter, "probe-plugin", "", "", IssueScanRefusal, 1, 0)
	if err != nil || page.Counts[IssueScanRefusal] != 0 || len(page.Items) != 0 {
		t.Fatalf("resolved refusal page: %+v, %v", page, err)
	}

	// Missing covers follow the plugin's artwork slots, like the Library
	// Health missing-artwork dimension: a poster does not count for a plugin
	// that only supplies square art, and no slots means no missing covers.
	for _, tc := range []struct {
		slots []string
		want  int
	}{{[]string{"square"}, 3}, {nil, 0}} {
		st.SetLibraryHealthProfiler(func(string) LibraryHealthProfile {
			return LibraryHealthProfile{Plugin: true, Searchable: true, DefaultArtworkSlots: tc.slots}
		})
		page, err := st.LibraryHealthIssues(ctx, filter, "probe-plugin", "", "", IssueMissingCover, 10, 0)
		if err != nil || page.Counts[IssueMissingCover] != tc.want || len(page.Items) != tc.want {
			t.Fatalf("slots %v missing covers: %+v, %v, want %d", tc.slots, page, err, tc.want)
		}
	}
}

func TestLibraryHealthIssuesSplitHeuristic(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	lib, err := st.CreateLibrary(ctx, "Split fixtures", false, "probe-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	type candidate struct {
		title string
		path  string
	}
	cases := []struct {
		name       string
		candidates []candidate
		extraFile  string
		want       int
	}{
		{"consecutive", []candidate{{"Title Part 01", "a.m4b"}, {"TITLE - Part 2", "b.m4b"}, {"Title Part 3", "c.m4b"}}, "", 3},
		{"quoted directory", []candidate{{"Title Part 1", `a"b/a.m4b`}, {"Title Part 2", `a"b/b.m4b`}}, "", 2},
		{"different folders", []candidate{{"Title Part 1", "a/a.m4b"}, {"Title Part 2", "b/b.m4b"}}, "", 0},
		{"different stems", []candidate{{"Title Part 1", "a.m4b"}, {"Another Part 2", "b.m4b"}}, "", 0},
		{"unmarked", []candidate{{"Title 1", "a.m4b"}, {"Title 2", "b.m4b"}}, "", 0},
		{"number gap", []candidate{{"Title Part 1", "a.m4b"}, {"Title Part 3", "b.m4b"}}, "", 0},
		{"starts after one", []candidate{{"Title Part 2", "a.m4b"}, {"Title Part 3", "b.m4b"}}, "", 0},
		{"repeated ordinal", []candidate{{"Title Part 1", "a.m4b"}, {"Title Part 2", "b.m4b"}, {"Title Part 02", "c.m4b"}}, "", 0},
		{"alternate version", []candidate{{"Title Part 1", "a.m4b"}, {"Title Part 2", "b.m4b"}}, "version", 0},
		{"second Part", []candidate{{"Title Part 1", "a.m4b"}, {"Title Part 2", "b.m4b"}}, "part", 0},
		{"isolated", []candidate{{"Title Part 1", "a.m4b"}}, "", 0},
	}
	byID := map[string]string{}
	for i, tc := range cases {
		for j, item := range tc.candidates {
			dir := fmt.Sprintf("/fixtures/split/%d", i)
			media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
				LibraryID: lib.ID, Path: dir + "/" + item.path, Title: item.title,
				Container: "m4b", Codec: "aac", ContentFingerprint: fmt.Sprintf("sha256:%d-%d", i, j),
			})
			if err != nil {
				t.Fatal(err)
			}
			byID[string(media.ID)] = tc.name
			if tc.extraFile != "" && j == 0 {
				version, ordinal := "", 1
				if tc.extraFile == "version" {
					version, ordinal = "alternate", 0
				}
				id := fmt.Sprintf("additional-%d", i)
				if _, err := st.catalogW.ExecContext(ctx, `
					INSERT INTO media_file (id, content_fingerprint, media_id, path, version_label, part_ordinal)
					VALUES (?, ?, ?, ?, ?, ?)`, id, "sha256:"+id, media.ID, dir+"/alt.m4b", version, ordinal); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	page, err := st.LibraryHealthIssues(ctx, LibraryFilter{AllLibraries: true}, "probe-plugin", "", "", IssueSuspectedSplit, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	actual := map[string]int{}
	for _, item := range page.Items {
		actual[byID[item.ID]]++
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if actual[tc.name] != tc.want {
				t.Errorf("split candidates = %d, want %d", actual[tc.name], tc.want)
			}
		})
	}
	if page.Counts[IssueSuspectedSplit] != 5 || len(page.Items) != 5 {
		t.Fatalf("split page has %d items, count %d, want 5", len(page.Items), page.Counts[IssueSuspectedSplit])
	}
}
