package store

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	sdk "github.com/beamfall/plugin-sdk"
)

func TestBuildTagRestoreMapLimitsToWrittenKeys(t *testing.T) {
	prior := map[string][]string{
		"cnID": {"123456"}, "TYER": {"2001"}, "TIT2": {"Old"},
		"----:com.apple.iTunes:ASIN": {"B0"},
	}
	got := buildTagRestoreMap(prior, []string{"TIT2", "TDRC", "TXXX:ASIN", "TALB"})
	want := map[string][]string{
		"TIT2": {"Old"}, "TYER": {"2001"}, "TDRC": {}, "TDAT": {},
		"----:com.apple.iTunes:ASIN": {"B0"}, "TALB": {},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restore = %v, want %v", got, want)
	}
}

func TestLongerStemOwnsItsSidecars(t *testing.T) {
	rules := buildMergedCompanionRules(nil, nil)
	folder := unitFolder{stems: map[string][]string{"movie": {"movie.mp4"}, "movie.part.ii": {"movie.part.ii.mp4"}}}
	if !folder.belongsToLongerStem("Movie.Part.II.srt", "movie", rules) {
		t.Error("a sidecar of the longer title was claimed")
	}
	if folder.belongsToLongerStem("Movie.en.srt", "movie", rules) {
		t.Error("the shorter title lost its own sidecar")
	}
}

func TestHygieneKeepsShowFilesAndOtherLibraries(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true}
	root := t.TempDir()
	season := filepath.Join(root, "Show", "Season 01")
	nested := filepath.Join(root, "private")
	for _, dir := range []string{season, nested} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"Show/tvshow.nfo", "private/secret.srt", "orphan.srt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var other LibraryID
	if err := st.catalogR.QueryRowContext(ctx, `SELECT id FROM library WHERE id <> 'library-local' LIMIT 1`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, other, []string{nested}); err != nil {
		t.Fatal(err)
	}
	importFileOnDisk(t, st, "library-local", filepath.Join(season, "ep.mp4"), "Episode", "oshash-episode")

	report, err := st.AuditLibraryDiskHygiene(ctx, "library-local", &sdk.FileManagementSpec{
		StorageBacked:     true,
		CompanionSidecars: []sdk.CompanionSidecarSpec{{Kind: "nfo", MatchMode: "folder-fixed", FixedNames: []string{"tvshow.nfo"}}},
		HygieneRules:      &sdk.DiskHygieneSpec{FlagUnmatchedSidecars: true},
	}, filter)
	if err != nil {
		t.Fatal(err)
	}
	var orphans []string
	for _, f := range report.Findings {
		if f.Category == HygieneOrphanSidecars {
			orphans = append(orphans, filepath.Base(f.Path))
		}
	}
	if !reflect.DeepEqual(orphans, []string{"orphan.srt"}) {
		t.Fatalf("orphans = %v", orphans)
	}
}

func TestReverseMapReadsID3v23Date(t *testing.T) {
	spec := &sdk.FileManagementSpec{TagWriteback: &sdk.TagWritebackSpec{FieldMappings: []sdk.TagFieldMappingSpec{
		{Source: "media.date", FormatKeys: map[string]string{"id3v2": "TDRC"}},
	}}}
	got := reverseMapDiskTags(map[string][]string{"TYER": {"2020"}, "TDAT": {"0605"}}, "a.mp3", spec)
	if !reflect.DeepEqual(got["date"], []string{"2020-05-06"}) {
		t.Fatalf("date = %v", got["date"])
	}
}

func TestFixedNameGlob(t *testing.T) {
	if !matchesFixedName([]string{"*.opf"}, "dune.opf") || matchesFixedName([]string{"*.opf"}, "dune.pdf") {
		t.Error("glob did not select by extension")
	}
	if !matchesFixedName([]string{"a[1].txt"}, "a[1].txt") || matchesFixedName([]string{"a[1].txt"}, "a1.txt") {
		t.Error("a name without a star is literal")
	}
}
