package plugin

import (
	_ "embed"
	"strings"

	"github.com/beamfall/core/internal/capabilities"
)

//go:embed official-roots.json
var releaseRoots string

// Preserve explicit linker overrides. Unstamped and development Docker builds
// must never contact the official registry by default.
func init() {
	if officialTrustRootsJSON == "" && capabilities.ReleaseVersion != "" && !strings.HasPrefix(capabilities.ReleaseVersion, "development") {
		officialTrustRootsJSON = releaseRoots
	}
}
