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

func TestFirstPartyBundlesSupportsPreviewClips(t *testing.T) {
	want := map[plugin.ID]bool{
		"filmtv":  true,
		"archive": true,
	}
	for _, bundle := range firstPartyBundles() {
		if got, expected := bundle.SupportsPreviewClips, want[bundle.ID]; got != expected {
			t.Errorf("first-party bundle %s SupportsPreviewClips = %v, want %v", bundle.ID, got, expected)
		}
	}
}
