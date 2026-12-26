package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
	sdk "github.com/beamfall/plugin-sdk"
)

// readBackSpec maps one tag to a field of each type.
func readBackSpec() *sdk.FileManagementSpec {
	field := func(name, key string) sdk.TagFieldMappingSpec {
		return sdk.TagFieldMappingSpec{Source: "media." + name, FormatKeys: map[string]string{"id3v2": key}, Writable: true}
	}
	return &sdk.FileManagementSpec{StorageBacked: true, TagWriteback: &sdk.TagWritebackSpec{
		Formats:       []string{"id3v2"},
		FieldMappings: []sdk.TagFieldMappingSpec{field("position", "TRCK"), field("released", "TDRC"), field("rate", "TBPM"), field("mood", "TCOM")},
	}}
}

func writeTagsFile(t *testing.T, path string, tags map[string]string) {
	t.Helper()
	values := map[string][]string{}
	for key, value := range tags {
		values[key] = []string{value}
	}
	data, err := tagwrite.WriteID3(append([]byte{0xff, 0xfb, 0x90, 0}, make([]byte, 400)...), ".mp3", values, nil, tagwrite.WriteOptions{})
	writeScopeOK(t, err)
	writeAt(t, path, string(data))
}

func fieldsOf(t *testing.T, st *Store, id MediaID) map[string]MediaField {
	t.Helper()
	fields, err := mediaFieldsTx(t.Context(), st.catalogR, id)
	writeScopeOK(t, err)
	out := map[string]MediaField{}
	for _, field := range fields {
		out[field.Name] = field
	}
	return out
}

func readBack(t *testing.T, st *Store, types map[string]EntityFieldType) BulkOpBatch {
	t.Helper()
	req := FilePlanRequest{LibraryID: undoScopeLibrary, Kind: FilePlanReadTags, FieldTypes: types}
	batch, err := applyPlan(st, req, readBackSpec(), previewPlan(t, st, req, readBackSpec()))
	writeScopeOK(t, err)
	return batch
}

// A value read from a tag keeps the declared type of its field, as filters look
// for it there, and is no longer the filename parser's to refresh.
func TestReadTagsStoresTypedValuesOfItsOwn(t *testing.T) {
	st, root := namingLibrary(t)
	path := filepath.Join(root, "a.mp3")
	id := importFileOnDisk(t, st, undoScopeLibrary, path, "A", "")
	writeTagsFile(t, path, map[string]string{"TRCK": "3/12", "TDRC": "2020-05-06", "TBPM": "fast", "TCOM": "calm"})
	before := []MediaField{{Name: "position", Type: EntityFieldNumber, Number: 1}, {Name: "rate", Type: EntityFieldNumber, Number: 90}}
	writeScopeOK(t, st.SetMediaFields(t.Context(), id, before))
	execWriteScopeSQL(t, st, `INSERT OR REPLACE INTO media_field_provenance(media_id, field, source, parser_owned) VALUES (?, 'position', ?, ?)`,
		id, MutationSourceScan, parserOwnedStable)
	execWriteScopeSQL(t, st, `INSERT OR REPLACE INTO media_field_provenance(media_id, field, source) VALUES (?, 'mood', ?)`, id, MutationSourceHydrated)

	batch := readBack(t, st, map[string]EntityFieldType{
		"position": EntityFieldNumber, "released": EntityFieldDate, "rate": EntityFieldNumber, "mood": EntityFieldText,
	})
	for _, want := range []MediaField{
		{Name: "position", Type: EntityFieldNumber, Number: 3},
		{Name: "released", Type: EntityFieldDate, Date: time.Date(2020, 5, 6, 0, 0, 0, 0, time.UTC)},
		{Name: "rate", Type: EntityFieldNumber, Number: 90}, // the tag holds no number
		{Name: "mood", Type: EntityFieldText, Text: "calm"},
	} {
		if got := fieldsOf(t, st, id)[want.Name]; got != want {
			t.Errorf("%s = %+v, want %+v", want.Name, got, want)
		}
	}
	for _, name := range []string{"position", "mood"} {
		var source MutationSource
		var owned int
		writeScopeOK(t, st.catalogR.QueryRowContext(t.Context(),
			`SELECT source, parser_owned FROM media_field_provenance WHERE media_id = ? AND field = ?`, id, name).Scan(&source, &owned))
		if source != MutationSourceScan || owned != parserOwnedNone {
			t.Errorf("%s comes from %q, parser mark %d", name, source, owned)
		}
	}
	undoPlan(t, st, batch)
	if got := fieldsOf(t, st, id); len(got) != 2 || got["position"] != before[0] || got["rate"] != before[1] {
		t.Errorf("fields after the undo = %+v, want %+v", got, before)
	}
}

// Each file of an item journals the values the one before it left.
func TestUndoReadTagsOfTwoFilesRestoresTheFirstValue(t *testing.T) {
	st, root := namingLibrary(t)
	paths := []string{filepath.Join(root, "a.mp3"), filepath.Join(root, "b.mp3")}
	id := importParts(t, st, "Two", paths...)
	writeTagsFile(t, paths[0], map[string]string{"TCOM": "first"})
	writeTagsFile(t, paths[1], map[string]string{"TCOM": "second"})
	want := MediaField{Name: "mood", Type: EntityFieldText, Text: "original"}
	writeScopeOK(t, st.SetMediaFields(t.Context(), id, []MediaField{want}))
	batch := readBack(t, st, nil)
	if got := fieldsOf(t, st, id)["mood"].Text; got != "second" {
		t.Fatalf("mood = %q, want both files read", got)
	}
	undoPlan(t, st, batch)
	if got := fieldsOf(t, st, id)["mood"]; got != want {
		t.Fatalf("mood after the undo = %+v, want %+v", got, want)
	}
}

func TestParseFilenamesStoresDeclaredTypes(t *testing.T) {
	st, root := namingLibrary(t)
	id := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "07 Seven.mp4"), "Old", "")
	execWriteScopeSQL(t, st, `INSERT OR REPLACE INTO media_field_provenance(media_id, field, source) VALUES (?, 'title', ?)`, id, MutationSourceHydrated)
	types := map[string]EntityFieldType{"position": EntityFieldNumber}
	_, err := st.ParseFilenamesApply(t.Context(), undoScopeLibrary, nil, "{position} {title}", false, types, everyLibrary, time.Now())
	writeScopeOK(t, err)
	if got, want := fieldsOf(t, st, id)["position"], (MediaField{Name: "position", Type: EntityFieldNumber, Number: 7}); got != want {
		t.Errorf("position = %+v, want %+v", got, want)
	}
	var source MutationSource
	writeScopeOK(t, st.catalogR.QueryRowContext(t.Context(), `SELECT source FROM media_field_provenance WHERE media_id = ? AND field = 'title'`, id).Scan(&source))
	if source != MutationSourceScan {
		t.Errorf("the title still comes from %q", source)
	}
}
