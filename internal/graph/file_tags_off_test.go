package graph

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	sdk "github.com/beamfall/plugin-sdk"
)

// Every edit that writes tags leaves media files as they are, says nothing went
// wrong, and still writes the .nfo of an item that has one.
func TestEditsLeaveMediaFilesAlone(t *testing.T) {
	ctx := t.Context()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	storetest.SetLibraryPlugin(t, dataDir, "library-local", "fixture-films")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	keys := func(title, tags string) []string { return []string{title, tags} }
	formats := map[string][]string{"id3v2": keys("TIT2", "TCON"), "mp4": keys("©nam", "©gen"), "mkv": keys("TITLE", "GENRE"), "nfo-sidecar": keys("title", "tag")}
	writeback := &sdk.TagWritebackSpec{FieldMappings: []sdk.TagFieldMappingSpec{
		{Source: "title", Writable: true, FormatKeys: map[string]string{}},
		{Source: "tags", Writable: true, FormatKeys: map[string]string{}, MultiValue: "repeat"},
	}}
	for format, names := range formats {
		writeback.Formats = append(writeback.Formats, format)
		for i, name := range names {
			writeback.FieldMappings[i].FormatKeys[format] = name
		}
	}
	reg, err := plugin.NewRegistry([]sdk.Bundle{{
		ID: "fixture-films", Version: "1.0.0", SDKFloor: sdk.Version, SDKCeiling: sdk.Version,
		DisplayName: sdk.LocaleString{"en": "Films"}, MediaLabel: sdk.LocaleString{"en": "Film"}, MediaClasses: []string{"video"},
		Layouts: []sdk.LayoutSpec{{ID: "browse", Role: "browse", Sections: []sdk.SectionSpec{{
			ID: "all", Kind: "grid", Title: sdk.LocaleString{"en": "All"}, ArtworkSlot: "poster", Source: sdk.SourceSpec{Kind: "all-items"},
		}}}},
		FileManagement: &sdk.FileManagementSpec{StorageBacked: true, FolderUnitMode: "none",
			CompanionSidecars: []sdk.CompanionSidecarSpec{{Kind: "metadata", MatchMode: "stem-exact", Extensions: []string{"nfo"}, RenameWithMedia: true}},
			TagWriteback:      writeback,
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	openManagerAdminSession(t, st)
	handler := NewHandler(manifest.NewService(st, nil, reg), auth.NewService(st), st, reg)
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	run := func(query, field string, vars map[string]any) {
		t.Helper()
		var out any
		execGraph(t, handler, authorizeManager, query, vars, field, &out)
	}
	run(`mutation($libraryID:String!){ setFileManagementPolicy(libraryID:$libraryID, tagWritebackMode:"on-edit", coupleSidecars:true){ tagWritebackMode } }`,
		"setFileManagementPolicy", map[string]any{"libraryID": "library-local"})
	var tag struct{ ID string }
	execGraph(t, handler, authorizeManager, `mutation{ createTag(name:"Chosen tag"){ id } }`, nil, "createTag", &tag)

	routes := []struct {
		name, wrote string
		edit        func(id string)
	}{
		{"single edit", "Edited title", func(id string) {
			run(`mutation($id:String!){ editMediaMetadata(mediaID:$id, title:"Edited title"){ title } }`, "editMediaMetadata", map[string]any{"id": id})
		}},
		{"tag assignment", "Chosen tag", func(id string) {
			run(`mutation($tag:String!,$id:String!){ assignTag(tagID:$tag, targetType:"media", targetID:$id){ targetID } }`, "assignTag", map[string]any{"tag": tag.ID, "id": id})
		}},
		{"bulk tag assignment", "", func(id string) {
			run(`mutation($tags:[String!]!,$ids:[String!]!){ bulkAssignTags(tagIDs:$tags, targetType:"media", targetIDs:$ids, mode:"replace"){ affected } }`,
				"bulkAssignTags", map[string]any{"tags": []string{tag.ID}, "ids": []string{id}})
		}},
		{"names from files", "film", func(id string) {
			run(`mutation($id:[String!]!){ parseFilenamesApply(libraryID:"library-local", mediaIDs:$id, mask:"{title}"){ batchID } }`, "parseFilenamesApply", map[string]any{"id": []string{id}})
		}},
		{"bulk edit", "Bulk title", func(id string) {
			run(`mutation($ids:[String!]!,$fields:[MediaFieldInput!]!){ bulkEditApply(mediaIDs:$ids, fields:$fields){ batchID } }`, "bulkEditApply",
				map[string]any{"ids": []string{id}, "fields": []map[string]any{{"name": "title", "type": "text", "value": "Bulk title"}}})
		}},
	}
	for _, name := range []string{"film.mp3", "film.mp4", "film.mkv"} {
		for _, sidecar := range []bool{false, true} {
			dir := filepath.Join(root, name+map[bool]string{true: " with nfo"}[sidecar])
			path, nfo := filepath.Join(dir, name), filepath.Join(dir, "film.nfo")
			want, err := os.ReadFile(filepath.Join("..", "store", "testdata", "tags-off", name)) //nolint:gosec // a fixture of this repository.
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, want, 0o600); err != nil { //nolint:gosec // test temp path.
				t.Fatal(err)
			}
			if sidecar {
				if err := os.WriteFile(nfo, []byte("<movie><title>Old</title></movie>"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{LibraryID: "library-local", Path: path, Title: "Catalog title",
				Container: "mp4", Codec: "h264", Class: store.MediaClassVideo, ContentFingerprint: store.HashMediaFilePath(path)})
			if err != nil {
				t.Fatal(err)
			}
			for _, route := range routes {
				if route.name == "names from files" { // an edit locked the title
					if _, err := st.SetMediaFieldLock(ctx, media.ID, "title", false, store.LibraryFilter{Revealed: true, AllLibraries: true}); err != nil {
						t.Fatal(err)
					}
				}
				route.edit(string(media.ID))
				if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) { //nolint:gosec // test temp path.
					t.Fatalf("%s changed by a %s (%v)", path, route.name, err)
				}
				if sidecar {
					if got, err := os.ReadFile(nfo); err != nil || !strings.Contains(string(got), route.wrote) { //nolint:gosec // test temp path.
						t.Fatalf("%s after a %s = %s (%v), want %q in it", nfo, route.name, got, err, route.wrote)
					}
				}
			}
			resp := postGraphJSON(t, handler, authorizeManager,
				`query($id:[String!]!){ filePlanPreview(libraryID:"library-local", kind:"write-tags", mediaIDs:$id){ planHash } }`, map[string]any{"id": []string{string(media.ID)}})
			if refused := len(resp.Errors) == 1 && strings.Contains(resp.Errors[0].Message, "does not write tags into media files"); refused == sidecar {
				t.Fatalf("plan for %s = %+v", dir, resp.Errors)
			}
		}
	}
	if strings.Contains(log.String(), "writeback") {
		t.Fatalf("an edit logged a failed writeback:\n%s", log.String())
	}
	var libraries []LibraryInfo
	execGraph(t, handler, authorizeManager, `query { libraries { id fileManagementSpec { storageBacked capabilities } } }`, nil, "libraries", &libraries)
	for _, library := range libraries {
		if spec := library.FileManagementSpec; spec != nil &&
			(slices.Contains(spec.Capabilities, "manage.files.tags.embedded") || !slices.Contains(spec.Capabilities, "manage.files.sidecars")) {
			t.Fatalf("capabilities = %v", spec.Capabilities)
		}
	}
}
