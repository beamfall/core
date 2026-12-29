package graph

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

const libraryFolderTestQuery = `query($libraryID: String!, $path: String, $limit: Int, $offset: Int) {
	libraryFolder(libraryID: $libraryID, path: $path, limit: $limit, offset: $offset) {
		path
		rootCount
		crumbs { path name }
		folders { path name mediaCount }
		total
		items { id kind title }
	}
}`

// newFolderLibraryHandler serves the demo seed, whose open demo Library is
// rooted at its own folder (<data>/seed-media/demo/library-demo-open).
func newFolderLibraryHandler(t *testing.T) (handler *Handler, root string) {
	t.Helper()
	dataDir := storetest.MigratedDataDir(t)
	st, err := store.Open(context.Background(), dataDir, store.Options{SeedProfile: store.SeedProfileDemo})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	root = filepath.Join(dataDir, "seed-media", "demo", "library-demo-open")
	return newTestHandlerWithStore(st), root
}

func TestLibraryFolderOpensTheRootAndListsMediaByFolder(t *testing.T) {
	t.Parallel()
	handler, root := newFolderLibraryHandler(t)

	var top LibraryFolderResponse
	execGraph(t, handler, authorizeDemoViewer, libraryFolderTestQuery,
		map[string]any{"libraryID": "library-demo-open", "limit": 2}, "libraryFolder", &top)
	if top.Path != root || top.RootCount != 1 || len(top.Crumbs) != 1 || top.Crumbs[0].Name != "library-demo-open" {
		t.Fatalf("single root did not open: %+v", top)
	}
	if len(top.Folders) != 0 || top.Total == 0 || len(top.Items) != 2 || top.Items[0].Kind != "media" {
		t.Fatalf("root folder = %+v, want a page of 2 Media and no subfolders", top)
	}
}

func TestLibraryFolderRefusesPathsOutsideTheLibrary(t *testing.T) {
	t.Parallel()
	handler, root := newFolderLibraryHandler(t)
	for name, variables := range map[string]map[string]any{
		"outside":  {"libraryID": "library-demo-open", "path": filepath.Dir(root)},
		"escape":   {"libraryID": "library-demo-open", "path": filepath.Join(root, "..", "..")},
		"relative": {"libraryID": "library-demo-open", "path": "seed-media/demo/library-demo-open"},
		"missing":  {"path": root},
	} {
		resp := postGraphJSON(t, handler, authorizeDemoViewer, libraryFolderTestQuery, variables)
		if len(resp.Errors) == 0 {
			t.Fatalf("%s: libraryFolder answered %s", name, resp.Data["libraryFolder"])
		}
		if strings.Contains(resp.Errors[0].Message, "unavailable") {
			t.Fatalf("%s: error %q is not a client error", name, resp.Errors[0].Message)
		}
	}
}

func TestLibraryFolderHidesLibrariesOutsideTheSessionScope(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	resp := postGraphJSON(t, handler, authorizeViewer, libraryFolderTestQuery, map[string]any{"libraryID": "library-archive"})
	if len(resp.Errors) == 0 || resp.Errors[0].Message != "unknown library" {
		t.Fatalf("unrevealed library answered %s (errors %+v)", resp.Data["libraryFolder"], resp.Errors)
	}
	var revealed LibraryFolderResponse
	execGraph(t, handler, authorizeRevealed, libraryFolderTestQuery,
		map[string]any{"libraryID": "library-archive"}, "libraryFolder", &revealed)
}
