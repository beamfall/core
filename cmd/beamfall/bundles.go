package main

import (
	"github.com/beamfall/core/internal/plugin"
	audiobook "github.com/beamfall/plugin-audiobook"
	familyarchive "github.com/beamfall/plugin-familyarchive"
	filmtv "github.com/beamfall/plugin-filmtv"
	karaoke "github.com/beamfall/plugin-karaoke"
	music "github.com/beamfall/plugin-music"
	photos "github.com/beamfall/plugin-photos"
	podcasts "github.com/beamfall/plugin-podcasts"
)

// firstPartyBundles lists the first-party plugin bundles compiled into the
// server binary. cmd is the sole composer of external plugin modules
// (ARCHITECTURE §2). Distribution-specific optional modules are appended by
// build-tagged composition files so excluded modules leave no binary or module
// dependency footprint.
func firstPartyBundles() []plugin.Bundle {
	bundles := []plugin.Bundle{
		filmtv.Bundle(),
		music.Bundle(),
		podcasts.Bundle(),
		photos.Bundle(),
		audiobook.Bundle(),
		familyarchive.Bundle(),
		karaoke.Bundle(),
	}
	return append(bundles, optionalFirstPartyBundles()...)
}
