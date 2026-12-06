//go:build !beamfall_appstore

package main

import (
	"github.com/beamfall/core/internal/plugin"
	livetv "github.com/beamfall/plugin-livetv"
)

// optionalFirstPartyBundles are acquisition-adjacent modules compiled only
// into direct distributions. The build tag keeps their entire dependency
// closure outside App Store binaries rather than hiding them at runtime.
func optionalFirstPartyBundles() []plugin.Bundle {
	return []plugin.Bundle{livetv.Bundle()}
}
