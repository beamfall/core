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

func TestReleaseTrustRoots(t *testing.T) {
	for _, tt := range []struct{ version, override, want string }{
		{"", "", ""},
		{"development", "", ""},
		{"development+src.1234", "", ""},
		{"v1.0.0", "", releaseRoots},
		{"v1.0.0", "{}", "{}"},
		{"development", "{}", "{}"},
	} {
		if got := releaseTrustRoots(tt.version, tt.override); got != tt.want {
			t.Errorf("releaseTrustRoots(%q, %q) = %q, want %q", tt.version, tt.override, got, tt.want)
		}
	}
}
