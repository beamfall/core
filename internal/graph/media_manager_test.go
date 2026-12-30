package graph

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestMediaManagerGraphQLRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	srcFolder := filepath.Join(root, "Unsorted")
	dstFolder := filepath.Join(root, "Organized")
	for _, d := range []string{srcFolder, dstFolder} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	mediaPath := filepath.Join(srcFolder, "Dune (2021).mkv")
	sidecarPath := filepath.Join(srcFolder, "Dune (2021).en.srt")
	if err := os.WriteFile(mediaPath, []byte("dune"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sidecarPath, []byte("1\n00:00:00,000 --> 00:00:01,000\nHi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: mediaPath, Title: "Dune",
		Container: "mkv", Codec: "h264", Class: store.MediaClassVideo,
		ContentFingerprint: "fp-dune", Year: 2021,
	}); err != nil {
		t.Fatal(err)
	}

	reg, err := plugin.NewRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(manifest.NewService(st, nil, reg), auth.NewService(st), st, reg)

	var tree ManagedFolderNodeInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!,$depth:Int){ mediaManagerFolderTree(libraryID:$libraryID, depth:$depth){ name itemCount unmatchedCount children { name path itemCount } } }`,
		map[string]any{"libraryID": "library-local", "depth": 3},
		"mediaManagerFolderTree", &tree,
	)
	if tree.ItemCount != 1 {
		t.Fatalf("tree itemCount = %d, want 1", tree.ItemCount)
	}

	var items MediaManagerItemsResultInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!,$folderPath:String,$filter:String){ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath, filter:$filter){ total items { id title filePath unmatched } } }`,
		map[string]any{"libraryID": "library-local", "folderPath": srcFolder, "filter": "all"},
		"mediaManagerItems", &items,
	)
	if items.Total != 1 || items.Items[0].FilePath != mediaPath {
		t.Fatalf("items = %+v", items)
	}

	var meta FolderMetadataInfo
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$folderPath:String!,$title:String,$year:Int,$tags:[String!]){ setFolderMetadata(libraryID:$libraryID, folderPath:$folderPath, title:$title, year:$year, tags:$tags){ title year tags } }`,
		map[string]any{"libraryID": "library-local", "folderPath": dstFolder, "title": "Curated", "year": 2021, "tags": []string{"sci-fi"}},
		"setFolderMetadata", &meta,
	)
	if meta.Title != "Curated" || meta.Year != 2021 || len(meta.Tags) != 1 {
		t.Fatalf("setFolderMetadata = %+v", meta)
	}

	var preview ManagedMovePlanInfo
	execGraph(t, handler, authorizeManager,
		`query($sourceLibraryID:String!,$paths:[String!]!,$destinationFolderPath:String!){ previewManagedMediaMove(sourceLibraryID:$sourceLibraryID, paths:$paths, destinationFolderPath:$destinationFolderPath){ sidecarCount hasConflicts items { sourcePath destinationPath kind } } }`,
		map[string]any{"sourceLibraryID": "library-local", "paths": []string{mediaPath}, "destinationFolderPath": dstFolder},
		"previewManagedMediaMove", &preview,
	)
	if preview.SidecarCount != 1 || preview.HasConflicts || len(preview.Items) != 2 {
		t.Fatalf("preview = %+v", preview)
	}

	var moved ManagedMoveResultInfo
	execGraph(t, handler, authorizeManager,
		`mutation($sourceLibraryID:String!,$paths:[String!]!,$destinationFolderPath:String!){ moveManagedMedia(sourceLibraryID:$sourceLibraryID, paths:$paths, destinationFolderPath:$destinationFolderPath){ movedCount sidecarCount } }`,
		map[string]any{"sourceLibraryID": "library-local", "paths": []string{mediaPath}, "destinationFolderPath": dstFolder},
		"moveManagedMedia", &moved,
	)
	if moved.MovedCount != 2 || moved.SidecarCount != 1 {
		t.Fatalf("moved = %+v", moved)
	}
	if _, err := os.Lstat(filepath.Join(dstFolder, "Dune (2021).en.srt")); err != nil {
		t.Fatalf("companion sidecar missing after move: %v", err)
	}
}
