package graph

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestMediaManagerItemsResolvesCompanionsOncePerPage counts the Library's
// file rule lookups, one for each time companions are resolved: a page needs
// one however many files it lists, and none when it does not select sidecars.
func TestMediaManagerItemsResolvesCompanionsOncePerPage(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	const files = 12
	for i := range files {
		// Embedded tags are not read from .mkv, so only companions look up rules.
		stem := filepath.Join(root, fmt.Sprintf("Film %02d", i))
		for _, path := range []string{stem + ".mkv", stem + ".en.srt"} {
			if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: "library-local", Path: stem + ".mkv", Title: filepath.Base(stem),
			Container: "mkv", Codec: "h264", Class: store.MediaClassVideo,
			ContentFingerprint: "fp-" + filepath.Base(stem),
		}); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := plugin.NewRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(manifest.NewService(st, nil, reg), auth.NewService(st), st, reg)
	var lookups atomic.Int64
	st.SetFileManagementResolver(func(string) store.FileManagementPlugin {
		lookups.Add(1)
		return store.FileManagementPlugin{}
	})

	for name, tc := range map[string]struct {
		selection string
		lookups   int64
		sidecars  int
	}{
		"selected":           {`{ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ total items { id sidecars { relPath } } } }`, 1, 1},
		"in a fragment":      {`{ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ items { ...F } } } fragment F on MediaManagerItemInfo { id sidecars { relPath } }`, 1, 1},
		"in a repeated read": {`{ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ total } mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ items { id sidecars { relPath } } } }`, 1, 1},
		"not selected":       {`{ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ total items { id title } } }`, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			lookups.Store(0)
			var page MediaManagerItemsResultInfo
			execGraph(t, handler, authorizeManager, `query($libraryID:String!,$folderPath:String)`+tc.selection,
				map[string]any{"libraryID": "library-local", "folderPath": root}, "mediaManagerItems", &page)
			if len(page.Items) != files {
				t.Fatalf("items = %d, want %d", len(page.Items), files)
			}
			for _, item := range page.Items {
				if len(item.Sidecars) != tc.sidecars || tc.sidecars == 1 && item.Sidecars[0].RelPath != item.Title+".en.srt" {
					t.Errorf("%s sidecars = %+v", item.Title, item.Sidecars)
				}
			}
			if got := lookups.Load(); got != tc.lookups {
				t.Errorf("rule lookups = %d, want %d", got, tc.lookups)
			}
		})
	}
}

// Reading embedded tags can read a whole file, so the page does it only for a
// query that asks for them. Each read looks up the Library's tag rules once.
func TestMediaManagerItemsReadsDiskTagsOnlyWhenSelected(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "Song.mp3")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "Song",
		Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio, ContentFingerprint: "fp-song",
	}); err != nil {
		t.Fatal(err)
	}
	reg, err := plugin.NewRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(manifest.NewService(st, nil, reg), auth.NewService(st), st, reg)
	var lookups atomic.Int64
	st.SetFileManagementResolver(func(string) store.FileManagementPlugin {
		lookups.Add(1)
		return store.FileManagementPlugin{}
	})
	for name, tc := range map[string]struct {
		selection string
		reads     bool
	}{
		"selected":           {`{ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ items { id diskTags { field } } } }`, true},
		"aliased":            {`{ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ rows: items { id onDisk: diskTags { field } } } }`, true},
		"in a fragment":      {`{ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ items { ...F } } } fragment F on MediaManagerItemInfo { id diskTags { field } }`, true},
		"not selected":       {`{ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ items { id title } } }`, false},
		"another name in it": {`{ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ items { id diskTags: title } } }`, false},
	} {
		t.Run(name, func(t *testing.T) {
			lookups.Store(0)
			var page map[string]any
			execGraph(t, handler, authorizeManager, `query($libraryID:String!,$folderPath:String)`+tc.selection,
				map[string]any{"libraryID": "library-local", "folderPath": root}, "mediaManagerItems", &page)
			if len(page) == 0 {
				t.Fatal("empty page")
			}
			if got := lookups.Load() > 0; got != tc.reads {
				t.Errorf("read disk tags = %v, want %v", got, tc.reads)
			}
		})
	}
}
