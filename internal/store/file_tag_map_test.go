package store

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/beamfall/plugin-sdk"
)

func TestMediaCatalogTagMapCarriesEveryCreditParentAndTag(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	id := importFileOnDisk(t, st, "library-local", filepath.Join(t.TempDir(), "e.mp3"), "Episode", "tag-map")
	if _, err := st.catalogW.Exec(`INSERT INTO entity(id,library_id,kind,title) VALUES
		('g1','library-local','genre','Drama'),('g2','library-local','genre','Crime'),
		('s','library-local','season','Season 2'),('w','library-local','show','My Show');
		INSERT INTO entity_relation(from_entity_id, relation, to_media_id) VALUES
		('g1','genre-of',?),('g2','genre-of',?),('s','season-episode',?);
		INSERT INTO entity_relation(from_entity_id, relation, to_entity_id) VALUES ('w','season-of','s');
		INSERT INTO tag(id,name,created_at_ms,updated_at_ms) VALUES ('t','Keeper',1,1);
		INSERT INTO media_tag(media_id,tag_id) VALUES (?,'t')`, id, id, id, id); err != nil {
		t.Fatal(err)
	}
	got, err := mediaCatalogTagMapSQL(ctx, st.catalogR, id)
	if err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string][]string{
		"rel.genre-of.title":                 {"Drama", "Crime"},
		"rel.season-episode.season-of.title": {"My Show"},
		"tags":                               {"Keeper"},
	} {
		if !slices.Equal(got[token], want) {
			t.Errorf("%s = %v, want %v", token, got[token], want)
		}
	}
}

func TestImportableDiskTagsKeepsOnlyMappedMediaFields(t *testing.T) {
	spec := &sdk.FileManagementSpec{TagWriteback: &sdk.TagWritebackSpec{FieldMappings: []sdk.TagFieldMappingSpec{
		{Source: "media.code", FormatKeys: map[string]string{"mp4": "CODE"}},
		{Source: "rel.produced.title", FormatKeys: map[string]string{"mp4": "STUDIO"}},
		{Source: "tags", FormatKeys: map[string]string{"mp4": "KEYWORDS"}},
	}}}
	disk := map[string][]string{"CODE": {"A1"}, "STUDIO": {"S"}, "KEYWORDS": {"k"}, "©nam": {"x"}, "encoder": {"e"}, "title": {"T"}}
	got := importableDiskTags(disk, "a.mp4", spec)
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, []string{"code", "title"}) {
		t.Fatalf("importable keys = %v", keys)
	}
}

func TestFolderSidecarBelongsTo(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	dir := t.TempDir()
	id := importFileOnDisk(t, st, "library-local", filepath.Join(dir, "one.mp3"), "One", "one")
	sidecar := func(name string) bool {
		return folderSidecarBelongsTo(ctx, st.catalogR, "library-local", id,
			FileUnitCompanion{Path: filepath.Join(dir, name), MatchMode: "folder-fixed"})
	}
	if sidecar("tvshow.nfo") || !sidecar("metadata.json") {
		t.Fatal("a sole item takes its folder JSON but never a folder .nfo")
	}
	importFileOnDisk(t, st, "library-local", filepath.Join(dir, "two.mp3"), "Two", "two")
	if sidecar("metadata.json") {
		t.Fatal("a shared folder sidecar belongs to no single item")
	}
}
