package scan

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestScanMissingRatioGuardCleansUncleanedRoot proves the guard counts the
// present files under an uncleaned scan root (CORE-0587 gap 1): a root given
// as "<root>//" would otherwise match no catalogued path, count zero present
// files and let a mass missing pass through unguarded.
func TestScanMissingRatioGuardCleansUncleanedRoot(t *testing.T) {
	root, st, paths := seedScannedLibrary(t, missingRatioGuardMinPresent+10)
	removed := int(float64(len(paths))*missingRatioGuardThreshold) + 1
	for _, path := range paths[:removed] {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	uncleaned := root + string(filepath.Separator) + string(filepath.Separator)
	logs := captureScanWarnings(t)
	if _, err := Scan(context.Background(), st, nil, nil, nil, nil, nil, Request{LibraryID: "library-local", Root: uncleaned}); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if !strings.Contains(logs.String(), "missing-ratio guard") {
		t.Fatalf("warnings = %q, want the missing-ratio guard reason", logs.String())
	}
	if live := liveScanPaths(t, st); !slices.Equal(live, paths) {
		t.Fatalf("live files = %q, want all %q still present", live, paths)
	}
}
