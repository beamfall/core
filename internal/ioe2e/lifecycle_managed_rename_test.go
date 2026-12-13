//go:build io_e2e

package ioe2e

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/apptest"
)

// TestFsManagedRenameJourney renames a scanned, cataloged Library file over
// HTTP (renameManagedPath, Manager role) and asserts both durable effects of
// store.RenameManagedPath (internal/store/managed_file_ops.go): the bytes moved
// on disk from the old name to the new one, and the catalog's media_files row
// for that Media now reports the new path (read back over mediaFiles).
//
// io:fs-managed-rename
func TestFsManagedRenameJourney(t *testing.T) {
	h, _, root := scanRealMediaRoot(t)
	client := devManagerHeaders(h.Client)

	want, err := os.ReadFile(filepath.Join(root, "clip.mp4")) //nolint:gosec // G304: path under t.TempDir
	if err != nil {
		t.Fatalf("read scanned file: %v", err)
	}
	mediaID, oldPath := findScannedMediaFile(t, client, root, "clip.mp4")

	q := `mutation($libraryID:String!,$path:String!,$name:String!){ renameManagedPath(libraryID:$libraryID, path:$path, name:$name){ path kind } }`
	resp := client.POST("/api/graphql", "application/json",
		graphqlBody(t, q, map[string]any{"libraryID": "library-local", "path": oldPath, "name": "clip-renamed.mp4"}))
	var out struct {
		Data struct {
			RenameManagedPath struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"renameManagedPath"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	resp.JSON(&out)
	if len(out.Errors) != 0 {
		t.Fatalf("renameManagedPath errors: %+v", out.Errors)
	}
	newPath := filepath.Join(filepath.Dir(oldPath), "clip-renamed.mp4")
	// The mutation reports the resolved path, while the catalog keeps the
	// scanner's spelling of the root, which differs when the root passes
	// through a symlink (macOS /var -> /private/var; CORE-4439).
	if got := out.Data.RenameManagedPath; !sameFile(t, got.Path, newPath) || got.Kind != "file" {
		t.Fatalf("renameManagedPath = %+v, want file at %s", got, newPath)
	}

	if _, err := os.Lstat(oldPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("old path %s still present after rename (err=%v)", oldPath, err)
	}
	got, err := os.ReadFile(newPath) //nolint:gosec // G304: path under t.TempDir
	if err != nil {
		t.Fatalf("renamed file missing at %s: %v", newPath, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("renamed file %s holds %d bytes, want the original %d", newPath, len(got), len(want))
	}
	paths, errs := mediaFilePaths(t, client, mediaID)
	if len(errs) != 0 || len(paths) != 1 || paths[0] != newPath {
		t.Fatalf("catalog paths for %s after rename = %v (errors %v), want [%s]", mediaID, paths, errs, newPath)
	}
}

// sameFile reports whether a and b resolve to the same existing path.
func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// findScannedMediaFile lists the Media directly in the scanned root over HTTP
// (libraryFolder) and returns the one whose cataloged file is named base, with
// that file's path.
func findScannedMediaFile(t *testing.T, c *apptest.Client, root, base string) (string, string) {
	t.Helper()
	resp := c.POST("/api/graphql", "application/json",
		graphqlBody(t, `query($libraryID:String!,$path:String){ libraryFolder(libraryID:$libraryID, path:$path, limit:50){ items { id } } }`,
			map[string]any{"libraryID": "library-local", "path": root}))
	var out struct {
		Data struct {
			LibraryFolder struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			} `json:"libraryFolder"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	resp.JSON(&out)
	if len(out.Errors) != 0 {
		t.Fatalf("libraryFolder errors: %+v", out.Errors)
	}
	items := out.Data.LibraryFolder.Items
	for _, item := range items {
		paths, errs := mediaFilePaths(t, c, item.ID)
		if len(errs) != 0 {
			t.Fatalf("mediaFiles(%s) errors: %v", item.ID, errs)
		}
		for _, path := range paths {
			if filepath.Base(path) == base {
				return item.ID, path
			}
		}
	}
	t.Fatalf("no Media in %s has a file named %s; items=%+v", root, base, items)
	return "", ""
}

// mediaFilePaths returns the cataloged file paths for mediaID over mediaFiles,
// plus any GraphQL error messages.
func mediaFilePaths(t *testing.T, c *apptest.Client, mediaID string) ([]string, []string) {
	t.Helper()
	q := `query($mediaID:String!){ mediaFiles(mediaID:$mediaID){ path } }`
	resp := c.POST("/api/graphql", "application/json",
		graphqlBody(t, q, map[string]any{"mediaID": mediaID}))
	var out struct {
		Data struct {
			MediaFiles []struct {
				Path string `json:"path"`
			} `json:"mediaFiles"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	resp.JSON(&out)
	errs := make([]string, len(out.Errors))
	for i, e := range out.Errors {
		errs[i] = e.Message
	}
	paths := make([]string, len(out.Data.MediaFiles))
	for i, f := range out.Data.MediaFiles {
		paths[i] = f.Path
	}
	return paths, errs
}
