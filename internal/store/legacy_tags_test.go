package store

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	sdk "github.com/beamfall/plugin-sdk"
)

// The files in testdata/legacy-tags were made with ffmpeg. Their title and
// artist claim to be UTF-8 and hold Windows-1252. The v2.3 one differs from
// title.mp3 in its version byte only.
var legacyTagFiles = []legacyTagFile{
	{"title.flac", "vorbis", "TITLE", "ARTIST"},
	{"title.mp3", "id3v2", "TIT2", "TPE1"},
	{"title-v23.mp3", "id3v2", "TIT2", "TPE1"},
	{"title.m4a", "mp4", "©nam", "©ART"},
}

type legacyTagFile struct{ name, family, title, artist string }

const (
	legacyTitle  = "Bj\xf6rk"
	legacyArtist = "Mot\xf6rhead"
)

type legacyTagsFixture struct {
	st   *Store
	id   MediaID
	path string
	spec *sdk.FileManagementSpec
	now  time.Time
}

// newLegacyTags catalogs a real file under title. diskTitle, of the length of
// legacyTitle, replaces the one in the file.
func newLegacyTags(t *testing.T, file legacyTagFile, title, diskTitle string) legacyTagsFixture {
	t.Helper()
	f := legacyTagsFixture{st: openSeeded(t), now: time.Unix(1700260000, 0)}
	f.st.AllowEmbeddedTagWritesForTest()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetLibraryRoots(context.Background(), "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetLibraryFileManagementPolicy(context.Background(), "library-local", FileManagementPolicy{
		TagWritebackMode: TagWritebackManualOnly,
	}, LibraryFilter{AllLibraries: true}, f.now); err != nil {
		t.Fatal(err)
	}
	f.path = filepath.Join(root, "track"+filepath.Ext(file.name))
	f.id = importFileOnDisk(t, f.st, "library-local", f.path, title, "legacy")
	data, err := os.ReadFile(filepath.Join("testdata", "legacy-tags", file.name))
	if err != nil {
		t.Fatal(err)
	}
	if data = bytes.Replace(data, []byte(legacyTitle), []byte(diskTitle), 1); !bytes.Contains(data, []byte(diskTitle)) || !bytes.Contains(data, []byte(legacyArtist)) {
		t.Fatal("fixture lacks its legacy tags")
	}
	if err := os.WriteFile(f.path, data, 0o600); err != nil { //nolint:gosec // G703: test temp path.
		t.Fatal(err)
	}
	f.spec = tagWriteSpec(file.family, file.title)
	return f
}

func (f *legacyTagsFixture) preview(t *testing.T, kind FilePlanKind) (FilePlanRequest, FilePlan) {
	t.Helper()
	req := FilePlanRequest{LibraryID: "library-local", Kind: kind, MediaIDs: []MediaID{f.id}}
	plan, err := f.st.FilePlanPreview(context.Background(), req, f.spec, LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	req.ExpectedPlanHash = plan.PlanHash
	return req, plan
}

func (f *legacyTagsFixture) apply(t *testing.T, req FilePlanRequest) BulkOpBatch {
	t.Helper()
	batch, _, err := f.st.FilePlanApply(context.Background(), req, f.spec, LibraryFilter{AllLibraries: true}, f.now)
	if err != nil {
		t.Fatal(err)
	}
	return batch
}

func (f *legacyTagsFixture) undo(t *testing.T, batch BulkOpBatch) BulkOpBatch {
	t.Helper()
	undone, err := f.st.UndoBatch(context.Background(), batch.ID, LibraryFilter{AllLibraries: true}, f.now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return undone
}

func (f *legacyTagsFixture) wantInFile(t *testing.T, want ...string) {
	t.Helper()
	data, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	// ID3v2.3 frames are written as UTF-16.
	utf16LE := func(text string) (out []byte) {
		for _, u := range utf16.Encode([]rune(text)) {
			out = binary.LittleEndian.AppendUint16(out, u)
		}
		return out
	}
	for _, text := range want {
		if !bytes.Contains(data, []byte(text)) && (!utf8.ValidString(text) || !bytes.Contains(data, utf16LE(text))) {
			t.Errorf("%s lacks %q", filepath.Base(f.path), text)
		}
	}
	if bytes.Contains(data, []byte("\uFFFD")) || bytes.Contains(data, utf16LE("\uFFFD")) {
		t.Errorf("%s holds U+FFFD", filepath.Base(f.path))
	}
}

func (f *legacyTagsFixture) catalogTitle(t *testing.T) (title string) {
	t.Helper()
	if err := f.st.catalogR.QueryRow(`SELECT title FROM media WHERE id=?`, f.id).Scan(&title); err != nil {
		t.Fatal(err)
	}
	return title
}

func TestLegacyTagsSurviveWriteAndUndo(t *testing.T) {
	for _, file := range legacyTagFiles {
		// Windows-1252 leaves 0x81 undefined, so that title has no text to restore.
		for name, title := range map[string]string{"accent": legacyTitle, "undefined": "Bj\x81rk"} {
			t.Run(file.name+"/"+name, func(t *testing.T) {
				f := newLegacyTags(t, file, "Homogenic", title)
				req, _ := f.preview(t, FilePlanWriteTags)
				batch := f.apply(t, req)
				f.wantInFile(t, "Homogenic", legacyArtist)
				if undone := f.undo(t, batch); len(undone.NotRestored) != 0 {
					t.Fatalf("not restored: %+v", undone.NotRestored)
				}
				f.wantInFile(t, title, legacyArtist)
			})
		}
	}
}

// Undo journals written before CORE-5044 reached the tag readers hold U+FFFD.
func TestUndoNeverWritesDamagedTags(t *testing.T) {
	for _, file := range legacyTagFiles {
		t.Run(file.name, func(t *testing.T) {
			f := newLegacyTags(t, file, "Homogenic", legacyTitle)
			req, _ := f.preview(t, FilePlanWriteTags)
			batch := f.apply(t, req)
			res, err := f.st.catalogW.Exec(`UPDATE op_batch_path_item SET prior_state =
				json_set(json_remove(prior_state, '$.prior.Raw'), '$.prior.Tags.' || json_quote(?), json_array(?)) WHERE batch_id = ?`,
				file.title, "Bj\uFFFDrk", batch.ID)
			if err != nil {
				t.Fatal(err)
			}
			if n, _ := res.RowsAffected(); n != 1 {
				t.Fatalf("journal rows = %d", n)
			}
			undone := f.undo(t, batch)
			if len(undone.NotRestored) != 1 || undone.NotRestored[0].Path != f.path || !strings.HasSuffix(undone.NotRestored[0].Reason, file.title) {
				t.Errorf("not restored = %+v, want the title", undone.NotRestored)
			}
			f.wantInFile(t, "Homogenic", legacyArtist)
		})
	}
}

func TestReadTagsReadsLegacyText(t *testing.T) {
	for _, file := range legacyTagFiles {
		for name, tc := range map[string]struct{ catalog, disk, want string }{
			"after the repair":  {"Björk", legacyTitle, "Björk"},
			"before the repair": {"Bj\uFFFDrk", legacyTitle, "Björk"},
			"undefined byte":    {"Björk", "Bj\x81rk", "Björk"},
		} {
			t.Run(file.name+"/"+name, func(t *testing.T) {
				f := newLegacyTags(t, file, tc.catalog, tc.disk)
				req, plan := f.preview(t, FilePlanReadTags)
				var diffs []FilePlanTagDiff
				for _, act := range plan.Actions {
					diffs = append(diffs, act.TagDiffs...)
				}
				if changes := tc.catalog != tc.want; changes != (len(diffs) == 1) || changes && diffs[0].NewValue != tc.want {
					t.Errorf("preview = %+v", diffs)
				}
				f.apply(t, req)
				if got := f.catalogTitle(t); got != tc.want {
					t.Errorf("title = %q, want %q", got, tc.want)
				}
			})
		}
	}
}

func TestWriteTagsKeepsFieldsDamagedInTheCatalog(t *testing.T) {
	for _, file := range legacyTagFiles {
		t.Run(file.name, func(t *testing.T) {
			f := newLegacyTags(t, file, "Bj\uFFFDrk", legacyTitle)
			left := func(act FilePlanAction) bool {
				return act.Op == fileOpSkip && act.SourcePath == f.path && act.ConflictMsg == tagDamagedReason+file.title
			}
			req, plan := f.preview(t, FilePlanWriteTags)
			if len(plan.Actions) != 1 || !left(plan.Actions[0]) {
				t.Fatalf("plan = %+v", plan.Actions)
			}
			if batch := f.apply(t, req); batch.Affected != 0 {
				t.Errorf("batch = %+v", batch)
			}
			f.wantInFile(t, legacyTitle, legacyArtist)

			// The other fields of the file are still written.
			f.spec.TagWriteback.FieldMappings = append(f.spec.TagWriteback.FieldMappings, sdk.TagFieldMappingSpec{
				Source: "media.artist", FormatKeys: map[string]string{file.family: file.artist}, Writable: true,
			})
			if err := f.st.SetMediaFields(context.Background(), f.id, []MediaField{{Name: "artist", Type: EntityFieldText, Text: "Lemmy"}}); err != nil {
				t.Fatal(err)
			}
			req, plan = f.preview(t, FilePlanWriteTags)
			if len(plan.Actions) != 2 || !slices.ContainsFunc(plan.Actions, left) {
				t.Fatalf("plan = %+v", plan.Actions)
			}
			batch := f.apply(t, req)
			f.wantInFile(t, legacyTitle, "Lemmy")
			f.undo(t, batch)
			f.wantInFile(t, legacyTitle, legacyArtist)
		})
	}
}

// A drive below a root that is not mounted leaves its empty mount point.
func TestFilePlanRefusesTheMountPointOfAnAbsentDrive(t *testing.T) {
	st, ctx, filter := openSeeded(t), context.Background(), LibraryFilter{AllLibraries: true}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "a.mp4")
	importFileOnDisk(t, st, "library-local", source, "A", "a")
	disk, other := filepath.Join(root, "disk"), filepath.Join(root, "other")
	for _, dir := range []string{disk, other} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanMove, Paths: []string{source}, DestinationFolder: disk}
	if _, err := st.FilePlanPreview(ctx, req, nil, filter); err != nil {
		t.Fatalf("an ordinary folder: %v", err)
	}
	if _, err := st.UpdateLibraryScanMounts(ctx, "library-local", func(mounts map[string]ScanMount) {
		mounts[disk] = ScanMount{Filesystem: "ef53:0a", Held: []byte("held")}
	}); err != nil {
		t.Fatal(err)
	}
	if plan, err := st.FilePlanPreview(ctx, req, nil, filter); err == nil || !strings.Contains(err.Error(), "drive is not available: "+disk) {
		t.Fatalf("plan = %+v, %v; want a refusal", plan, err)
	}
	req.DestinationFolder = other
	if _, err := st.FilePlanPreview(ctx, req, nil, filter); err != nil {
		t.Errorf("elsewhere in the root: %v", err)
	}
	if info, err := os.Stat("/dev"); err == nil {
		if _, mount, err := mountProbeLocation("/dev", info); err == nil && mount == "/dev" && !mountedAt("/dev") {
			t.Error("a mounted drive counts as absent")
		}
	}
}
