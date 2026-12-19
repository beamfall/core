package conformance

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// CORE-4769: the Live TV Dev fixtures compile only into development builds.
// Explicit -tags override any inherited through GOFLAGS, as script/release.sh does.
func TestDevelopmentLiveExcludedFromReleaseTags(t *testing.T) {
	if testing.Short() {
		t.Skip("lists the server's dependency graph")
	}
	const fixture = "github.com/beamfall/core/internal/app/devlive"
	for tags, want := range map[string]bool{
		"":                                    false,
		"beamfall_appstore":                   false,
		"beamfall_appstore,beamfall_dev_live": false,
		"beamfall_dev_live":                   true,
	} {
		out, err := exec.Command("go", "list", "-deps", "-tags="+tags, "github.com/beamfall/core/cmd/beamfall").Output() // #nosec G204 -- fixed tag sets.
		if err != nil {
			t.Fatalf("go list -tags=%q: %v", tags, err)
		}
		if got := slices.Contains(strings.Fields(string(out)), fixture); got != want {
			t.Errorf("-tags=%q: devlive linked = %v, want %v", tags, got, want)
		}
	}
}
