//go:build io_e2e

package ioe2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/apptest"
	"github.com/beamfall/core/internal/ffmpeg/ffmpegtest"
)

// requireNoGraphQLErrors fails loud if a GraphQL response carries an errors
// array, surfacing the messages.
func requireNoGraphQLErrors(t *testing.T, resp *apptest.Response) {
	t.Helper()
	var out struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	resp.JSON(&out)
	if len(out.Errors) != 0 {
		t.Fatalf("unexpected GraphQL errors: %+v", out.Errors)
	}
}

// scanRealMediaRoot drives the real library-scan happy-path end to end: boot a
// manager+admin harness, register an on-disk library root holding a real media
// file, trigger the scan over the wire (setLibraryRoots → scanLibrary), then
// drain the enqueued scan job (and its follow-on sweeps) through the
// App.RunPendingJobs seam. Returns the harness, the captured DataDir and the
// scanned library root (holding clip.mp4). The scan handler's filepath.WalkDir
// over the root IS the fs-scan-walk operation; a job that completes without
// error over a real-media tree proves the walk ran against real bytes (the
// handler probes every file it walks via ffmpeg).
func scanRealMediaRoot(t *testing.T) (*apptest.Harness, string, string) {
	t.Helper()
	ffmpegtest.Require(t) // the scan handler + artwork sweep probe/frame-grab real files
	const adminPassword = "scan-walk-admin"
	h, client, dataDir := bootFS(t, adminPassword)
	openAdminSession(t, client, adminPassword)

	// Canonical root: the store resolves symlinks (macOS /var -> /private/var),
	// so a symlinked temp dir would diverge from the cataloged paths.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve library root: %v", err)
	}
	src, err := os.ReadFile(fixtures(t).Path("av_basic"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "clip.mp4"), src, 0o644); err != nil {
		t.Fatalf("seed library root: %v", err)
	}
	// The scan skips files modified inside its stability window (a copy still
	// in flight), so age the seeded file past it or the walk imports nothing.
	settled := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(root, "clip.mp4"), settled, settled); err != nil {
		t.Fatalf("age seeded file: %v", err)
	}

	setRoots := `mutation($libraryID:String!,$roots:[String!]!){ setLibraryRoots(libraryID:$libraryID, roots:$roots){ id roots } }`
	resp := client.POST("/api/graphql", "application/json",
		graphqlBody(t, setRoots, map[string]any{"libraryID": "library-local", "roots": []string{root}}))
	requireNoGraphQLErrors(t, resp)

	scan := `mutation($libraryID:String!,$root:String!){ scanLibrary(libraryID:$libraryID, root:$root){ id kind status } }`
	resp = client.POST("/api/graphql", "application/json",
		graphqlBody(t, scan, map[string]any{"libraryID": "library-local", "root": root}))
	requireNoGraphQLErrors(t, resp)

	n, err := h.App.RunPendingJobs(ctx(t))
	if err != nil {
		t.Fatalf("RunPendingJobs (scan pipeline failed): %v", err)
	}
	if n < 1 {
		t.Fatalf("RunPendingJobs ran %d jobs, want >=1 (the scan job)", n)
	}
	return h, dataDir, root
}

// TestScanWalkJourney covers the real filesystem library walk.
//
// io:fs-scan-walk
func TestScanWalkJourney(t *testing.T) {
	scanRealMediaRoot(t)
}
