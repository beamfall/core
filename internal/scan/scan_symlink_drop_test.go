package scan

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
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
	scanBothWalks(t, Request{LibraryID: "library-local", Root: root, FollowExternalSymlinks: true}, func(t *testing.T, result Result) {
		if got := importedPaths(result); !slices.Equal(got, want) {
			t.Fatalf("imported %q, want %q", got, want)
		}
	})
}

// H6: by default, symlinked folders whose resolved targets lie outside the
// resolved Library root are skipped.
func TestScanSkipsExternalSymlinkedFolderByDefault(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	insideFile := writeScanFile(t, root, "Show/Inside.mp4", []byte("inside"))
	writeScanFile(t, outside, "Outside.mp4", []byte("outside"))
	link := filepath.Join(root, "Show", "External")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	want := []string{insideFile}
	scanBothWalks(t, Request{LibraryID: "library-local", Root: root}, func(t *testing.T, result Result) {
		if got := importedPaths(result); !slices.Equal(got, want) {
			t.Fatalf("imported %q, want %q", got, want)
		}
	})
}

// TestScanJobRoundTripsFollowExternalSymlinksAndHonorsLibrarySetting verifies
// the opt-in survives durable job marshaling and honors the Library setting.
func TestScanJobRoundTripsFollowExternalSymlinksAndHonorsLibrarySetting(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	insideFile := writeScanFile(t, root, "Show/Inside.mp4", []byte("inside"))
	writeScanFile(t, outside, "Outside.mp4", []byte("outside"))
	if err := os.Symlink(outside, filepath.Join(root, "Show", "External")); err != nil {
		t.Fatal(err)
	}

	job, err := NewJob(JobRequest{LibraryID: "library-local", Root: root, FollowExternalSymlinks: true})
	if err != nil {
		t.Fatalf("NewJob: %v", err)
	}
	req, err := requestFromJobPayload(job.Payload)
	if err != nil {
		t.Fatalf("requestFromJobPayload: %v", err)
	}
	if !req.FollowExternalSymlinks {
		t.Fatal("FollowExternalSymlinks did not round-trip through job payload")
	}

	// Verify Library setting enables external symlinks even for a default job
	// whose payload omits FollowExternalSymlinks.
	ctx := context.Background()
	st := storetest.Open(t)
	if err := st.SetLibraryFollowExternalSymlinks(ctx, "library-local", true); err != nil {
		t.Fatalf("SetLibraryFollowExternalSymlinks: %v", err)
	}
	res, err := ScanWithWorkerGovernor(ctx, st, nil, nil, nil, nil, nil, nil, nil, nil, Request{LibraryID: "library-local", Root: root})
	if err != nil {
		t.Fatalf("ScanWithWorkerGovernor: %v", err)
	}
	want := []string{filepath.Join(root, "Show", "External", "Outside.mp4"), insideFile}
	if got := importedPaths(res); !slices.Equal(got, want) {
		t.Fatalf("imported %q, want %q", got, want)
	}

	// Queued job with stale FollowExternalSymlinks=true must respect live policy
	// once an admin disables FollowExternalSymlinks before the job runs.
	st2 := storetest.Open(t)
	if err := st2.SetLibraryFollowExternalSymlinks(ctx, "library-local", false); err != nil {
		t.Fatalf("SetLibraryFollowExternalSymlinks(false): %v", err)
	}
	staleJob, err := NewJob(JobRequest{ID: "job-stale", LibraryID: "library-local", Root: root, FollowExternalSymlinks: true})
	if err != nil {
		t.Fatalf("NewJob stale: %v", err)
	}
	if _, err := st2.EnqueueJob(ctx, staleJob); err != nil {
		t.Fatalf("EnqueueJob stale: %v", err)
	}
	registry := jobs.NewRegistry(st2, "worker")
	registry.Register(JobKind, Handler(st2, nil, nil, nil, nil, nil))
	if _, err := registry.RunOne(ctx, nil, time.Now().UTC()); err != nil {
		t.Fatalf("RunOne(staleJob): %v", err)
	}
	media, err := st2.LibraryVisibleMedia(ctx, store.LibraryFilter{AllLibraries: true}, "library-local")
	if err != nil {
		t.Fatalf("LibraryVisibleMedia: %v", err)
	}
	var gotPaths []string
	for _, m := range media {
		if m.ID == "media-alpha" {
			continue
		}
		files, err := st2.MediaFilesForMedia(ctx, m.ID, store.LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatalf("MediaFilesForMedia(%s): %v", m.ID, err)
		}
		for _, f := range files {
			if f.Path == insideFile || f.Path == filepath.Join(root, "Show", "External", "Outside.mp4") {
				gotPaths = append(gotPaths, f.Path)
			}
		}
	}
	if wantPaths := []string{insideFile}; !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("stale job imported %q after revocation, want %q", gotPaths, wantPaths)
	}
}

// H6: symlinked folders whose resolved targets stay within the resolved Library
// root are still followed once without opting in to external symlinks.
func TestScanFollowsInRootSymlinkedFolder(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "Shared", "Season")
	targetFile := writeScanFile(t, target, "Episode 1.mp4", []byte("episode"))
	link := filepath.Join(root, "Alias", "Season")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	// "Shared/Season" is already inside the Library root, so the symlinked
	// alias is deduplicated and the file is imported once under Shared/Season.
	want := []string{targetFile}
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
