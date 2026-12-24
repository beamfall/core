package store

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
	sdk "github.com/beamfall/plugin-sdk"
)

func tagWriteSpec(family, key string) *sdk.FileManagementSpec {
	return &sdk.FileManagementSpec{StorageBacked: true, TagWriteback: &sdk.TagWritebackSpec{
		Formats:       []string{family},
		FieldMappings: []sdk.TagFieldMappingSpec{{Source: "title", FormatKeys: map[string]string{family: key}, Writable: true}},
	}}
}

func TestFilePlanDeclaredCompanionMetadata(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true}
	now := time.Unix(1700260000, 0)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetLibraryFileManagementPolicy(ctx, "library-local", FileManagementPolicy{
		TagWritebackMode: TagWritebackManualOnly, SidecarWritebackEnabled: true,
	}, filter, now); err != nil {
		t.Fatal(err)
	}
	primary := filepath.Join(root, "part.mp3")
	id := importFileOnDisk(t, st, "library-local", primary, "Book", "primary")
	if err := st.SetMediaFields(ctx, id, []MediaField{
		{Name: "abridged", Type: EntityFieldFlag, Flag: true},
		{Name: "release-date", Type: EntityFieldDate, Date: time.Date(2022, 4, 3, 0, 0, 0, 0, time.UTC)},
		{Name: "rating", Type: EntityFieldNumber, Number: 4.5},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.Exec(`INSERT INTO entity(id,library_id,kind,title) VALUES
		('a','library-local','person','First'),('b','library-local','person','Second'),
		('c','library-local','person','Third'),('d','library-local','series','Collection');
		INSERT INTO entity_relation(from_entity_id, relation, to_media_id, attributes) VALUES
		('a','credited-on',?, '{"role":"author, narrator"}'),('b','credited-on',?, '{"role":"author"}'),
		('c','credited-on',?, '{"role":"narrator"}'),('d','contains-book',?, '{"sequence":4.5}')`, id, id, id, id); err != nil {
		t.Fatal(err)
	}
	original := map[string]string{
		"metadata.json":  `{"title":"Old","custom":1234567890123456789}`,
		"metadata.opf":   `<package><metadata><dc:title xmlns:dc="http://purl.org/dc/elements/1.1/">Old</dc:title></metadata><manifest><item id="keep"/></manifest></package>`,
		"unrelated.json": `{"title":"Unrelated"}`,
	}
	for name, content := range original {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	spec := &sdk.FileManagementSpec{StorageBacked: true,
		CompanionSidecars: []sdk.CompanionSidecarSpec{{Kind: "metadata", MatchMode: "folder-fixed", FixedNames: []string{"metadata.json", "metadata.opf"}}},
		TagWriteback:      &sdk.TagWritebackSpec{Formats: []string{"json-sidecar", "opf-sidecar"}},
	}
	for _, keys := range [][3]string{
		{"title", "title", "dc:title"}, {"media.author", "authors", "dc:creator[aut]"}, {"media.narrator", "narrators", "dc:creator[nrt]"},
		{"rel.contains-book.title", "series", "calibre:series"}, {"rel.contains-book@attr.sequence", "seriesSequence", "calibre:series_index"},
		{"media.abridged", "abridged", "meta[abridged]"}, {"media.release-date", "publishedDate", "dc:date"}, {"media.rating", "rating", "calibre:rating"},
	} {
		spec.TagWriteback.FieldMappings = append(spec.TagWriteback.FieldMappings, sdk.TagFieldMappingSpec{
			Source: keys[0], Writable: true, MultiValue: "join-semicolon", FormatKeys: map[string]string{"json-sidecar": keys[1], "opf-sidecar": keys[2]},
		})
	}
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanWriteTags, MediaIDs: []MediaID{id}}
	plan, err := st.FilePlanPreview(ctx, req, spec, filter)
	if err != nil || len(plan.Actions) != 2 {
		t.Fatalf("preview %+v: %v", plan, err)
	}
	req.ExpectedPlanHash = plan.PlanHash
	batch, _, err := st.FilePlanApply(ctx, req, spec, filter, now)
	if err != nil || batch.Affected != 2 {
		t.Fatalf("apply %+v: %v", batch, err)
	}
	assertFileContent(t, primary, "Book bytes")
	assertFileContent(t, filepath.Join(root, "unrelated.json"), original["unrelated.json"])
	for _, name := range []string{"metadata.json", "metadata.opf"} {
		data, err := os.ReadFile(filepath.Join(root, name)) // #nosec G304 -- test temp dir
		if err != nil {
			t.Fatal(err)
		}
		var tags map[string][]string
		format := "json-sidecar"
		keep := "1234567890123456789"
		if name == "metadata.opf" {
			tags, err = tagwrite.ReadOPF(data)
			format = "opf-sidecar"
			keep = `<item id="keep"/>`
		} else {
			tags, err = tagwrite.ReadJSONSidecar(data)
		}
		if err != nil || !bytes.Contains(data, []byte(keep)) {
			t.Fatalf("%s: %v %s", name, err, data)
		}
		for i, want := range [][]string{{"Book"}, {"First", "Second"}, {"First", "Third"}, {"Collection"}, {"4.5"}, {"true"}, {"2022-04-03"}, {"4.5"}} {
			key := spec.TagWriteback.FieldMappings[i].FormatKeys[format]
			if !slices.Equal(tags[key], want) {
				t.Errorf("%s %s=%v want %v", name, key, tags[key], want)
			}
		}
	}
	// The second item is undone first. A conflict on the first must restore
	// the second exactly, and leave the newer external edit untouched.
	jsonPath := filepath.Join(root, "metadata.json")
	opfPath := filepath.Join(root, "metadata.opf")
	writtenJSON, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	writtenOPF, err := os.ReadFile(opfPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsonPath, []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, filter, now); err == nil {
		t.Fatal("overwrote newer sidecar")
	}
	assertFileContent(t, jsonPath, "external")
	assertFileContent(t, opfPath, string(writtenOPF))
	if err := os.WriteFile(jsonPath, writtenJSON, 0o600); err != nil { // #nosec G703 -- test temp dir
		t.Fatal(err)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, filter, now); err != nil {
		t.Fatal(err)
	}
	for name, content := range original {
		assertFileContent(t, filepath.Join(root, name), content)
	}
}

func TestFilePlanEmbeddedIdentityRollbackAndSymlinks(t *testing.T) {
	st := openSeeded(t)
	st.AllowEmbeddedTagWritesForTest()
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true}
	now := time.Unix(1700260000, 0)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetLibraryFileManagementPolicy(ctx, "library-local", FileManagementPolicy{TagWritebackMode: TagWritebackManualOnly}, filter, now); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "album")
	path := filepath.Join(dir, "disc", "track.mp3")
	id := importFileOnDisk(t, st, "library-local", path, "Track", "stale")
	audio := []byte{0xff, 0xfb, 0x90, 0, 1, 2, 3, 4, 5}
	if err := os.WriteFile(path, audio, 0o600); err != nil {
		t.Fatal(err)
	}
	spec := tagWriteSpec("id3v2", "TIT2")
	req := FilePlanRequest{LibraryID: "library-local", MediaIDs: []MediaID{id}, Kind: FilePlanWriteTags}
	plan, err := st.FilePlanPreview(ctx, req, spec, filter)
	if err != nil || len(plan.Actions) != 1 {
		t.Fatalf("preview: %+v %v", plan, err)
	}
	req.ExpectedPlanHash = plan.PlanHash
	swap := func(fn func() error) {
		t.Helper()
		outside := filepath.Join(t.TempDir(), "external")
		if err := os.Rename(dir, outside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, dir); err != nil {
			t.Fatal(err)
		}
		if err := fn(); err == nil {
			t.Fatal("accepted replaced parent symlink")
		}
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(outside, dir); err != nil {
			t.Fatal(err)
		}
	}
	apply := func() error {
		_, _, err := st.FilePlanApply(ctx, req, spec, filter, now)
		return err
	}
	swap(apply)
	forceRekeyFailure := func(fn func() error, want []byte) {
		t.Helper()
		if _, err := st.catalogW.Exec(`CREATE TRIGGER fail_rekey BEFORE INSERT ON media_file
			BEGIN SELECT RAISE(ABORT, 'forced rekey failure'); END`); err != nil {
			t.Fatal(err)
		}
		if err := fn(); err == nil || !strings.Contains(err.Error(), "forced rekey failure") {
			t.Fatalf("missing injected rekey failure: %v", err)
		}
		assertFileContent(t, path, string(want))
		if _, err := st.catalogW.Exec("DROP TRIGGER fail_rekey"); err != nil {
			t.Fatal(err)
		}
	}
	forceRekeyFailure(apply, audio)
	batch, _, err := st.FilePlanApply(ctx, req, spec, filter, now)
	if err != nil {
		t.Fatal(err)
	}
	checkIdentity := func() []byte {
		t.Helper()
		data, err := os.ReadFile(path) // #nosec G304 -- test temp dir
		if err != nil {
			t.Fatal(err)
		}
		var fp, hash string
		var size int64
		if err := st.catalogR.QueryRow(`SELECT content_fingerprint, oshash, size_bytes FROM media_file WHERE media_id=?`, id).Scan(&fp, &hash, &size); err != nil {
			t.Fatal(err)
		}
		sum := uint64(len(data))
		for i, b := range data {
			sum += 2 * (uint64(b) << (8 * (i % 8)))
		}
		wantFP, err := SampleMediaFileContentAt(ctx, bytes.NewReader(data), int64(len(data)))
		if err != nil || fp != wantFP || hash != fmt.Sprintf("%016x", sum) || size != int64(len(data)) {
			t.Fatalf("stale identity: %s %s %d (error %v)", fp, hash, size, err)
		}
		return data
	}
	written := checkIdentity()
	undo := func() error {
		_, err := st.UndoBatch(ctx, batch.ID, filter, now.Add(time.Minute))
		return err
	}
	swap(undo)
	forceRekeyFailure(undo, written)
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	if restored := checkIdentity(); !bytes.HasSuffix(restored, audio) || bytes.Equal(restored, written) {
		t.Fatalf("bad undo: %x", restored)
	}
}

func TestFilePlanWriteTagsRequiresPolicyAndMappings(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true}
	now := time.Unix(1700260000, 0)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	raw := filepath.Join(root, "photo.nef")
	id := importFileOnDisk(t, st, "library-local", raw, "Portrait", "raw")
	spec := tagWriteSpec("xmp-sidecar", "dc:title")
	req := FilePlanRequest{LibraryID: "library-local", MediaIDs: []MediaID{id}, Kind: FilePlanWriteTags}
	setPolicy := func(enabled bool) {
		t.Helper()
		if _, err := st.SetLibraryFileManagementPolicy(ctx, req.LibraryID, FileManagementPolicy{
			TagWritebackMode: TagWritebackManualOnly, SidecarWritebackEnabled: enabled,
		}, filter, now); err != nil {
			t.Fatal(err)
		}
	}
	check := func(n int) {
		t.Helper()
		plan, err := st.FilePlanPreview(ctx, req, spec, filter)
		if err != nil || len(plan.Actions) != n {
			t.Fatalf("want %d actions: %+v %v", n, plan, err)
		}
		req.ExpectedPlanHash = plan.PlanHash
	}
	setPolicy(false)
	check(0)
	setPolicy(true)
	spec.TagWriteback.FieldMappings[0].Writable = false
	check(0)
	spec.TagWriteback.FieldMappings[0].Writable = true
	spec.TagWriteback.Formats = []string{"xmp-embedded"}
	check(0)
	spec.TagWriteback.Formats = []string{"xmp-sidecar"}
	req.Fields = []string{"year"}
	check(0)
	req.Fields = nil
	check(1)
	setPolicy(false)
	if _, _, err := st.FilePlanApply(ctx, req, spec, filter, now); err == nil {
		t.Fatal("policy change allowed stale preview")
	}
	setPolicy(true)
	batch, _, err := st.FilePlanApply(ctx, req, spec, filter, now)
	if err != nil {
		t.Fatal(err)
	}
	sidecar := filepath.Join(root, "photo.xmp")
	if _, err := os.Stat(sidecar); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, filter, now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Fatalf("sidecar survived undo: %v", err)
	}
	assertFileContent(t, raw, "Portrait bytes")
}
