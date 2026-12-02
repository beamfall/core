package scan

import (
	"path/filepath"
	"strings"
	"testing"
)

// A scan root that is a filesystem or drive root already ends in a separator;
// the "under the root" prefix must not double it, or no catalogued file would
// count as under the root and the missing-pass guard would see an empty library.
func TestRootPrefixDoesNotDoubleSeparator(t *testing.T) {
	sep := string(filepath.Separator)
	root := filepath.VolumeName(t.TempDir()) + sep
	if got := rootPrefix(root); got != root {
		t.Fatalf("rootPrefix(%q) = %q, want it unchanged", root, got)
	}
	file := filepath.Join(root, "movies", "clip.mp4")
	if !strings.HasPrefix(file, rootPrefix(root)) {
		t.Fatalf("%q is not under rootPrefix(%q) = %q", file, root, rootPrefix(root))
	}
	if got, want := rootPrefix(filepath.Join(root, "movies")), filepath.Join(root, "movies")+sep; got != want {
		t.Fatalf("rootPrefix = %q, want %q", got, want)
	}
}
