package scan

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

func scanBothWalks(t *testing.T, req Request, check func(t *testing.T, result Result)) {
	t.Helper()
	for _, tc := range []struct {
		name    string
		workers WorkerGovernor
	}{
		{name: "sequential"},
		{name: "worker pool", workers: fixedGovernor(4)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := ScanWithWorkerGovernor(context.Background(), storetest.Open(t), nil, nil, nil, nil, nil, nil, nil, tc.workers, req)
			if err != nil {
				t.Fatalf("ScanWithWorkerGovernor: %v", err)
			}
			check(t, result)
		})
	}
}

func importedPaths(result Result) []string {
	var got []string
	for _, file := range result.Files {
		got = append(got, file.Path)
	}
	return got
}

// CORE-0364: a symlinked season folder imports under the link's path, once,
// and links back into the walk (a loop, the root) end it.
func TestScanFollowsSymlinkedFolderOnce(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeScanFile(t, outside, "Episode 1.mp4", []byte("episode one"))
	for link, target := range map[string]string{
		filepath.Join(outside, "Loop"):        outside,
		filepath.Join(outside, "Up"):          root,
		filepath.Join(root, "Show", "Season"): outside,
		filepath.Join(root, "Show", "Again"):  outside,
	} {
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	// "Again" sorts first, so it is the followed link and "Season" the
	// already-walked alias.
	want := []string{filepath.Join(root, "Show", "Again", "Episode 1.mp4")}
	scanBothWalks(t, Request{LibraryID: "library-local", Root: root}, func(t *testing.T, result Result) {
		if got := importedPaths(result); !slices.Equal(got, want) {
			t.Fatalf("imported %q, want %q", got, want)
		}
	})
}

// CORE-0364: release samples and video under the minimum size are dropped
// and counted; a film above it and a small audio file are not.
func TestScanDropsSampleAndUndersizedVideo(t *testing.T) {
	root := t.TempDir()
	film := writeScanFile(t, root, "Film/Film.mp4", make([]byte, 4096))
	track := writeScanFile(t, root, "Music/Track.mp3", []byte("short audio"))
	writeScanFile(t, root, "Film/movie-sample.mkv", make([]byte, 4096))
	writeScanFile(t, root, "Film/Sample/Clip.mp4", make([]byte, 4096))
	writeScanFile(t, root, "Film/Partial.mp4", make([]byte, 300))
	scanBothWalks(t, Request{LibraryID: "library-local", Root: root, MinVideoBytes: 1024}, func(t *testing.T, result Result) {
		if got := importedPaths(result); !slices.Equal(got, []string{film, track}) {
			t.Fatalf("imported %q, want %q", got, []string{film, track})
		}
		if result.FilesDropped != 3 {
			t.Fatalf("FilesDropped = %d, want 3", result.FilesDropped)
		}
	})
}
