package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	sdk "github.com/beamfall/plugin-sdk"
)

// TestResolveFileUnitsReadsEachFolderOnce: a page of files resolves to what
// each would alone, for one read of every folder it touches.
func TestResolveFileUnitsReadsEachFolderOnce(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	st.SetFileManagementResolver(func(string) FileManagementPlugin {
		return FileManagementPlugin{Spec: &sdk.FileManagementSpec{
			StorageBacked:  true,
			FolderUnitMode: "dedicated-media-dir",
			CompanionSidecars: []sdk.CompanionSidecarSpec{
				{Kind: "caption", MatchMode: "stem-dot", Extensions: []string{".srt"}, RenameWithMedia: true},
				{Kind: "artwork", MatchMode: "folder-fixed", FixedNames: []string{"poster.jpg"}},
			},
		}}
	})
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	shared, alone := filepath.Join(root, "Shared"), filepath.Join(root, "Alone")
	var paths []string
	for i := range 20 {
		path := filepath.Join(shared, fmt.Sprintf("Film %02d.mp4", i))
		importFileOnDisk(t, st, "library-local", path, fmt.Sprintf("Film %02d", i), fmt.Sprintf("oshash-%02d", i))
		write(filepath.Join(shared, fmt.Sprintf("Film %02d.en.srt", i)))
		paths = append(paths, path)
	}
	single := filepath.Join(alone, "Single.mp4")
	importFileOnDisk(t, st, "library-local", single, "Single", "oshash-single")
	write(filepath.Join(shared, "poster.jpg"))
	write(filepath.Join(alone, "poster.jpg"))
	paths = append(paths, single, filepath.Join(root, "Gone", "Missing.mp4"))
	// A folder that cannot be listed: a file stands where it should be.
	write(filepath.Join(root, "Broken"))
	broken := []string{filepath.Join(root, "Broken", "A.mp4"), filepath.Join(root, "Broken", "B.mp4")}

	want := map[string]FileUnit{}
	for _, path := range append(append([]string{}, paths...), broken...) {
		if unit, err := st.ResolveFileUnit(ctx, "library-local", path, nil); err == nil {
			want[path] = unit
		}
	}
	if len(want[paths[0]].Companions) != 1 || len(want[single].Companions) != 1 {
		t.Fatalf("fixture companions = %+v, %+v", want[paths[0]], want[single])
	}

	reads := map[string]int{}
	st.unitFolderReadHook = func(dir string) { reads[dir]++ }
	got, err := st.ResolveFileUnits(ctx, "library-local", append(append([]string{}, paths...), broken...))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("page units differ from single ones:\n got %+v\nwant %+v", got, want)
	}
	if len(reads) != 4 {
		t.Fatalf("folders read = %v, want 4", reads)
	}
	for dir, n := range reads {
		if n != 1 {
			t.Errorf("%s read %d times, want 1", dir, n)
		}
	}
}
