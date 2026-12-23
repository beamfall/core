package plugin

import (
	_ "embed"
	"strings"

	"github.com/beamfall/core/internal/capabilities"
)

//go:embed official-roots.json
var releaseRoots string

func init() {
	officialTrustRootsJSON = releaseTrustRoots(capabilities.ReleaseVersion, officialTrustRootsJSON)
}

// An explicit linker override wins. Unstamped and development Docker builds
// must never contact the official registry by default.
func releaseTrustRoots(version, override string) string {
	if override != "" || version == "" || strings.HasPrefix(version, "development") {
		return override
	}
	return releaseRoots
}
