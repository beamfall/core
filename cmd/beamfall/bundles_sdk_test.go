package main

import (
	"testing"

	"github.com/beamfall/core/internal/plugin"
)

// TestFirstPartyBundlesValidateAgainstEmbeddedSDK fails when an SDK bump
// strands a first-party bundle whose SDK range excludes the embedded
// sdk.Version (CORE-1425).
func TestFirstPartyBundlesValidateAgainstEmbeddedSDK(t *testing.T) {
	for _, bundle := range firstPartyBundles() {
		if err := plugin.Validate(bundle); err != nil {
			t.Errorf("first-party bundle %s: %v", bundle.ID, err)
		}
	}
}
