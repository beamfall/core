package store

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

// listsFixture is a hiddenFixture whose two items hold the same content, plus an
// item of its own that lies beside a hidden one, and files nobody claims.
type listsFixture struct {
	hiddenFixture
	mixed, mixedHidden MediaID
}

func newListsFixture(t *testing.T) listsFixture {
	t.Helper()
	f := listsFixture{hiddenFixture: newHiddenFixture(t, ".mp4", nil)}
	f.mixed = importFileOnDisk(t, f.st, undoScopeLibrary, f.path("Both/three.mp4"), "Three", "")
	f.mixedHidden = importFileOnDisk(t, f.st, undoScopeLibrary, f.path("Both/four.mp4"), "Four", "")
	for id, level := range map[MediaID]string{f.mixed: "low", f.mixedHidden: "high"} {
		writeScopeOK(t, f.st.SetMediaFields(t.Context(), id, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: level}}))
	}
	execWriteScopeSQL(t, f.st, `UPDATE media_file SET oshash = 'same' WHERE media_id IN (?, ?)`, f.shown, f.hidden)
	for _, name := range []string{"Kept/stray.srt", "Kept/junk.tmp", "Both/four.srt", "Seen/stray.srt"} {
		writeAt(t, f.path(name), "text")
	}
	return f
}

// leaks reports whether text names something the caller may not see.
func (f listsFixture) leaks(text string) bool {
	return strings.Contains(text, "Kept") || strings.Contains(text, "four") || strings.Contains(text, "Four") ||
		strings.Contains(text, string(f.hidden)) || strings.Contains(text, string(f.mixedHidden))
}

func TestHygieneAuditLeavesOutHiddenMedia(t *testing.T) {
	f := newListsFixture(t)
	f.st.AllowEmbeddedTagWritesForTest()
	spec := tagWriteSpec("mp4", "©nam")
	spec.HygieneRules = &sdk.DiskHygieneSpec{JunkGlobs: []string{"*.tmp"}, FlagUnmatchedSidecars: true}
	_, err := f.st.SetLibraryFileManagementPolicy(t.Context(), undoScopeLibrary, FileManagementPolicy{
		TagWritebackMode: TagWritebackManualOnly, CustomTemplate: "New/{title}.{ext}"}, everyLibrary, time.Now())
	writeScopeOK(t, err)

	all, err := f.st.AuditLibraryDiskHygiene(t.Context(), undoScopeLibrary, spec, everyLibrary)
	writeScopeOK(t, err)
	for _, category := range []DiskHygieneCategory{HygieneDuplicates, HygieneTagDrift, HygieneNamingDrift, HygieneJunkFiles, HygieneOrphanSidecars} {
		if all.Counts[string(category)] == 0 {
			t.Fatalf("an unrestricted audit has no %s: %+v", category, all.Findings)
		}
	}
	report, err := f.st.AuditLibraryDiskHygiene(t.Context(), undoScopeLibrary, spec, f.filter)
	writeScopeOK(t, err)
	for _, finding := range report.Findings {
		if f.leaks(finding.Path + finding.SuggestedPath + string(finding.MediaID)) {
			t.Errorf("finding names a hidden item: %+v", finding)
		}
		if finding.Category == HygieneDuplicates {
			t.Errorf("a duplicate of a hidden item is reported: %+v", finding)
		}
	}
	for _, category := range []DiskHygieneCategory{HygieneTagDrift, HygieneNamingDrift, HygieneOrphanSidecars} {
		if report.Counts[string(category)] == 0 {
			t.Errorf("the restricted audit lost its own %s", category)
		}
	}
}

func TestMediaManagerListsLeaveOutHiddenMedia(t *testing.T) {
	f := newListsFixture(t)
	want := []MediaID{f.shown, f.mixed}
	slices.Sort(want)
	for _, mode := range []string{"all", "unmatched", "missing-artwork", "duplicates", "trash"} {
		if mode == "trash" {
			writeScopeOK(t, f.st.TrashMedia(t.Context(), f.shown, everyLibrary))
			writeScopeOK(t, f.st.TrashMedia(t.Context(), f.hidden, everyLibrary))
		}
		got, err := f.st.MediaManagerItems(t.Context(), f.filter, MediaManagerItemQuery{LibraryID: undoScopeLibrary, Filter: mode})
		writeScopeOK(t, err)
		var ids []MediaID
		for _, item := range got.Items {
			ids = append(ids, item.ID)
		}
		slices.Sort(ids)
		expected := want
		switch mode {
		case "duplicates":
			expected = nil
		case "trash":
			expected = []MediaID{f.shown}
		}
		if !slices.Equal(ids, expected) || got.Total != len(expected) {
			t.Errorf("%s lists %v of %d, want %v", mode, ids, got.Total, expected)
		}
	}
	_, err := f.st.MediaManagerItems(t.Context(), f.filter, MediaManagerItemQuery{LibraryID: undoScopeLibrary, FolderPath: f.path("Kept")})
	_, missing := f.st.MediaManagerItems(t.Context(), f.filter, MediaManagerItemQuery{LibraryID: undoScopeLibrary, FolderPath: f.path("Nowhere")})
	if err == nil || missing == nil || err.Error() != missing.Error() {
		t.Errorf("a hidden folder answers %v, a missing one %v", err, missing)
	}

	trashed, err := f.st.TrashedMediaList(t.Context(), f.filter)
	writeScopeOK(t, err)
	if len(trashed) != 1 || trashed[0].ID != f.shown {
		t.Errorf("trash = %+v, want the visible item alone", trashed)
	}
}

func TestFolderTreesLeaveOutHiddenMedia(t *testing.T) {
	f := newListsFixture(t)
	tree, err := f.st.MediaManagerFolderTree(t.Context(), undoScopeLibrary, "", 3, f.filter)
	writeScopeOK(t, err)
	if tree.ItemCount != 2 {
		t.Errorf("the tree counts %d items, want 2", tree.ItemCount)
	}
	var names []string
	for _, folder := range tree.Children[0].Children {
		names = append(names, folder.Name)
	}
	if !slices.Equal(names, []string{"Both", "Seen"}) {
		t.Errorf("folders = %v", names)
	}
	if _, err := f.st.MediaManagerFolderTree(t.Context(), undoScopeLibrary, f.path("Kept"), 1, f.filter); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a hidden folder answers %v", err)
	}

	raw, err := f.st.FolderTree(t.Context(), undoScopeLibrary, "", 3, f.filter)
	writeScopeOK(t, err)
	seen := map[string]bool{}
	var walk func(FolderEntry)
	walk = func(entry FolderEntry) {
		if entry.Path != "" {
			seen[strings.TrimPrefix(entry.Path, f.root)] = true
		}
		for _, child := range entry.Children {
			walk(child)
		}
	}
	walk(raw)
	for path := range seen {
		if f.leaks(path) {
			t.Errorf("the folder browser lists %s", path)
		}
	}
	if !seen["/Both/three.mp4"] || !seen["/Seen/stray.srt"] {
		t.Errorf("the folder browser lost visible files: %v", seen)
	}
	if _, err := f.st.FolderTree(t.Context(), undoScopeLibrary, f.path("Both/four.mp4"), 0, f.filter); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a hidden file answers %v", err)
	}
}

func TestFolderMetadataOfHiddenMediaIsUnknown(t *testing.T) {
	f := newListsFixture(t)
	title := "Name"
	patch := FolderMetadataPatch{Title: &title}
	_, err := f.st.SetFolderMetadata(t.Context(), undoScopeLibrary, f.path("Kept"), patch, everyLibrary, time.Now())
	writeScopeOK(t, err)
	if meta, err := f.st.FolderMetadata(t.Context(), undoScopeLibrary, f.path("Kept"), f.filter); err == nil {
		t.Errorf("the details of a hidden folder read %+v", meta)
	}
	if _, err := f.st.SetFolderMetadata(t.Context(), undoScopeLibrary, f.path("Kept"), patch, f.filter, time.Now()); !errors.Is(err, errPlaneMediaNotFound) {
		t.Errorf("the details of a hidden folder were set: %v", err)
	}
	if _, err := f.st.SetFolderCoverImage(t.Context(), undoScopeLibrary, f.path("Kept"), []byte("image"), f.filter, time.Now()); !errors.Is(err, errPlaneMediaNotFound) {
		t.Errorf("the cover of a hidden folder was set: %v", err)
	}
	for _, name := range []string{"Seen", "Both", "."} {
		_, err := f.st.SetFolderMetadata(t.Context(), undoScopeLibrary, filepath.Join(f.root, name), patch, f.filter, time.Now())
		writeScopeOK(t, err)
	}
}

// One visible copy must not tell that a hidden one exists.
func TestDuplicateReadersLeaveOutHiddenMedia(t *testing.T) {
	f := newListsFixture(t)
	check := func(filter LibraryFilter, want int) {
		t.Helper()
		members, err := f.st.DuplicateMergeMembers(t.Context(), undoScopeLibrary, f.shown, filter)
		writeScopeOK(t, err)
		groups, err := f.st.HealthDuplicateGroups(t.Context(), undoScopeLibrary, filter)
		writeScopeOK(t, err)
		clusters, err := f.st.SelectedDuplicateClusters(t.Context(), undoScopeLibrary, []MediaID{f.shown, f.hidden}, filter)
		writeScopeOK(t, err)
		if len(members) != 2*want || len(groups) != want || len(clusters) != want {
			t.Errorf("members %v, groups %v, clusters %v, want %d", members, groups, clusters, want)
		}
	}
	check(everyLibrary, 1)
	check(f.filter, 0)
	members, err := f.st.DuplicateMergeMembers(t.Context(), undoScopeLibrary, f.hidden, f.filter)
	if err != nil || len(members) != 0 {
		t.Errorf("keeping a hidden item answers %v, %v", members, err)
	}

	// A third, visible copy makes a group again, without the hidden one.
	third := importFileOnDisk(t, f.st, undoScopeLibrary, f.path("Seen/copy.mp4"), "Copy", "same")
	writeScopeOK(t, f.st.SetMediaFields(t.Context(), third, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: "low"}}))
	check(f.filter, 1)
	members, err = f.st.DuplicateMergeMembers(t.Context(), undoScopeLibrary, f.shown, f.filter)
	if err != nil || slices.Contains(members, f.hidden) {
		t.Errorf("members = %v, %v", members, err)
	}
}

func TestLibraryHealthLeavesOutHiddenMedia(t *testing.T) {
	f := newListsFixture(t)
	writeScopeOK(t, f.st.RefreshLibraryHealthCache(t.Context(), time.Now()))
	health, err := f.st.LibraryHealthCounts(t.Context(), f.filter)
	writeScopeOK(t, err)
	at := slices.IndexFunc(health, func(h LibraryHealth) bool { return h.LibraryID == undoScopeLibrary })
	for dim, count := range health[at].Counts {
		items, err := f.st.LibraryHealthItems(t.Context(), undoScopeLibrary, dim, f.filter, 0)
		writeScopeOK(t, err)
		bulk, err := f.st.LibraryHealthBulkItems(t.Context(), undoScopeLibrary, dim, f.filter)
		writeScopeOK(t, err)
		if count != len(items) || len(bulk) != len(items) || dim == HealthDuplicate && count != 0 {
			t.Errorf("%s counts %d, lists %v", dim, count, items)
		}
		for _, item := range items {
			if f.leaks(string(item.MediaID)) {
				t.Errorf("%s lists a hidden item", dim)
			}
		}
	}
	all, err := f.st.LibraryHealthItems(t.Context(), undoScopeLibrary, HealthDuplicate, everyLibrary, 0)
	if err != nil || len(all) != 2 {
		t.Errorf("an unrestricted caller sees duplicates %v, %v", all, err)
	}
	for _, kind := range []LibraryIssueKind{IssueMissingCover, IssueUnmatched} {
		page, err := f.st.LibraryHealthIssues(t.Context(), f.filter, writeScopePlugin, "", "", kind, 50, 0)
		writeScopeOK(t, err)
		if page.Counts[kind] != len(page.Items) {
			t.Errorf("%s counts %d, lists %d", kind, page.Counts[kind], len(page.Items))
		}
		for _, item := range page.Items {
			if f.leaks(item.ID) {
				t.Errorf("%s lists a hidden item", kind)
			}
		}
	}
}
