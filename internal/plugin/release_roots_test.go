package plugin

import "testing"

func TestPinnedRegistryRoots(t *testing.T) {
	roots, err := ParseTrustRootsJSON([]byte(releaseRoots))
	if err != nil {
		t.Fatal(err)
	}
	sources := DefaultRegistryConfig(roots).Registries
	if len(sources) != 1 || sources[0].BaseURL != DefaultOfficialRegistryBaseURL || sources[0].AllowThirdParty || sources[0].AllowUnsigned {
		t.Fatal(sources)
	}
	if _, ok := roots.FirstPartyAuthorKeyIDs["beamfall-author-1"]; !ok || len(roots.Authors) != 1 || len(roots.Registries) != 1 || len(roots.Registries["beamfall-registry-1"].PublicKey) == 0 {
		t.Fatal("unexpected production roots")
	}
}
