package store

import (
	"os"
	"path/filepath"
	"testing"
)

// A parent the service can traverse (x) but not list (r) still resolves, so a
// symlink into it and the directory itself are one root (CORE-3268).
func TestLibraryRootsOverlapThroughUnlistableParent(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	base := t.TempDir()
	parent := filepath.Join(base, "parent")
	media := filepath.Join(parent, "media")
	if err := os.MkdirAll(media, 0o750); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(parent, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0o111); err != nil { // #nosec G302 -- test needs traverse-only
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o750) }) // #nosec G302 -- restore for TempDir cleanup

	if !LibraryRootsOverlap(media, filepath.Join(link, "media")) {
		t.Fatal("same directory through an unlistable parent was not seen as overlapping")
	}
	if LibraryRootsOverlap(media, filepath.Join(base, "other")) {
		t.Fatal("unrelated folders reported as overlapping")
	}
}
