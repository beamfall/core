package store

import (
	"errors"
	"fmt"
	"hash/crc64"
	"slices"
	"testing"
	"time"
)

func importAutomationMedia(t *testing.T, st *Store, library LibraryID, path string) MediaID {
	t.Helper()
	media, _, err := st.ImportMediaFile(t.Context(), ImportMediaFile{
		LibraryID:          library,
		Path:               path,
		Title:              "Automation " + path,
		Container:          "mkv",
		Codec:              "h264",
		ContentFingerprint: fmt.Sprintf("fp-%016x", crc64.Checksum([]byte(path), crc64.MakeTable(crc64.ISO))),
		OSHash:             fmt.Sprintf("%016x", crc64.Checksum([]byte(path), crc64.MakeTable(crc64.ISO))),
	})
	if err != nil {
		t.Fatalf("ImportMediaFile(%s): %v", path, err)
	}
	return media.ID
}

func TestMediaIDsByFilePathMatchesPresentFiles(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	id := importAutomationMedia(t, st, "library-local", "/media/local/show/one.mkv")

	got, err := st.MediaIDsByFilePath(ctx, "/media/local/show/../show/one.mkv")
	if err != nil || !slices.Equal(got, []MediaID{id}) {
		t.Fatalf("MediaIDsByFilePath = %v, %v; want [%s]", got, err, id)
	}
	if got, err := st.MediaIDsByFilePath(ctx, "/media/local/show/two.mkv"); err != nil || len(got) != 0 {
		t.Fatalf("unknown path = %v, %v; want none", got, err)
	}
	for _, bad := range []string{"", "show/one.mkv"} {
		var validation ValidationError
		if _, err := st.MediaIDsByFilePath(ctx, bad); !errors.As(err, &validation) {
			t.Fatalf("MediaIDsByFilePath(%q) error = %v, want ValidationError", bad, err)
		}
	}
	if err := st.MarkMediaFileMissing(ctx, "library-local", "/media/local/show/one.mkv"); err != nil {
		t.Fatalf("MarkMediaFileMissing: %v", err)
	}
	if got, err := st.MediaIDsByFilePath(ctx, "/media/local/show/one.mkv"); err != nil || len(got) != 0 {
		t.Fatalf("missing file = %v, %v; want none", got, err)
	}
}

func TestMediaIDsByMetadataCandidateMatchesScraperAndCandidate(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	first := importAutomationMedia(t, st, "library-local", "/media/local/c/1.mkv")
	second := importAutomationMedia(t, st, "library-local", "/media/local/c/2.mkv")
	other := importAutomationMedia(t, st, "library-local", "/media/local/c/3.mkv")
	for _, record := range []struct {
		id                         MediaID
		plugin, scraper, candidate string
	}{
		{first, "plugin.a", "scraper.a", "100"},
		{second, "plugin.a", "scraper.a", "100"},
		{other, "plugin.a", "scraper.b", "100"},
	} {
		if err := st.SetMediaMetadataProvenance(ctx, record.id, record.plugin, record.scraper, record.candidate); err != nil {
			t.Fatalf("SetMediaMetadataProvenance: %v", err)
		}
	}
	got, err := st.MediaIDsByMetadataCandidate(ctx, []MetadataScraper{{PluginID: "plugin.a", ScraperID: "scraper.a"}}, "100")
	want := []MediaID{first, second}
	slices.Sort(want)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("MediaIDsByMetadataCandidate = %v, %v; want %v", got, err, want)
	}
	if got, err := st.MediaIDsByMetadataCandidate(ctx, nil, "100"); err != nil || len(got) != 0 {
		t.Fatalf("no scrapers = %v, %v; want none", got, err)
	}
	if got, err := st.MediaIDsByMetadataCandidate(ctx, []MetadataScraper{{PluginID: "plugin.a", ScraperID: "scraper.a"}}, "101"); err != nil || len(got) != 0 {
		t.Fatalf("other candidate = %v, %v; want none", got, err)
	}
}

func TestVisibleMediaTrashStateAdmitsTrashedHidesOthers(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	all := LibraryFilter{AllLibraries: true, Revealed: true}
	trashed := importAutomationMedia(t, st, "library-local", "/media/local/t/1.mkv")
	if err := st.TrashMedia(ctx, trashed, all); err != nil {
		t.Fatalf("TrashMedia: %v", err)
	}
	ids := []MediaID{"media-alpha", "media-archive", trashed, "media-unknown"}

	local := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}
	got, err := st.VisibleMediaTrashState(ctx, ids, local)
	if err != nil {
		t.Fatalf("VisibleMediaTrashState: %v", err)
	}
	if len(got) != 2 || got["media-alpha"] || !got[trashed] {
		t.Fatalf("trash state = %v, want media-alpha present and %s trashed only", got, trashed)
	}
	visible, err := st.VisibleMediaBatch(ctx, ids, local)
	if err != nil {
		t.Fatalf("VisibleMediaBatch: %v", err)
	}
	if _, ok := visible[trashed]; ok {
		t.Fatal("VisibleMediaBatch must still skip trashed Media")
	}

	if _, err := st.PurgeTrashedBefore(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("PurgeTrashedBefore: %v", err)
	}
	got, err = st.VisibleMediaTrashState(ctx, ids, local)
	if err != nil {
		t.Fatalf("VisibleMediaTrashState after purge: %v", err)
	}
	if _, ok := got[trashed]; ok {
		t.Fatalf("purged Media still reported: %v", got)
	}
}
