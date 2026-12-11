package main

import (
	"testing"

	sdk "github.com/beamfall/plugin-sdk"
)

// CORE-4281, CORE-4282: the pinned plugin releases offer their metadata API
// keys as optional server-scoped credentials in Library setup. filmtv
// (CORE-4280) joins this table when its release passes core's registry.
// Each ref must reach the bundled setup fields as an optional server-scoped
// secret with a signup link and a degraded line.
func TestBundledSetupFieldsOfferServerScopedCredentialRefs(t *testing.T) {
	want := map[sdk.ID][]string{
		"music":     {"lastfm-api-key", "lastfm-api-secret"},
		"audiobook": {"google-books-api-key"},
	}
	got := map[sdk.ID]map[string]sdk.LibrarySetupField{}
	for _, bundle := range firstPartyBundles() {
		if _, ok := want[bundle.ID]; !ok {
			continue
		}
		refs := map[string]sdk.LibrarySetupField{}
		for _, spec := range sdk.EffectiveLibraryTypes(bundle) {
			for _, field := range spec.Setup.Fields {
				if field.Credential != nil && field.Credential.Ref != "" {
					refs[field.Credential.Ref] = field
				}
			}
		}
		got[bundle.ID] = refs
	}
	for id, wantRefs := range want {
		refs, ok := got[id]
		if !ok {
			t.Errorf("bundle %q is not compiled in", id)
			continue
		}
		for _, ref := range wantRefs {
			field, ok := refs[ref]
			if !ok {
				t.Errorf("bundle %q setup has no credential ref %q", id, ref)
				continue
			}
			c := field.Credential
			if c.EffectiveScope() != sdk.CredentialScopeServer || field.Required || c.SignupURL == "" || len(c.Degraded) == 0 {
				t.Errorf("bundle %q ref %q = required %v, %+v; want optional server-scoped with signup and degraded line", id, ref, field.Required, *c)
			}
		}
	}
}
