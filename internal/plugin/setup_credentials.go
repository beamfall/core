package plugin

import (
	"errors"
	"fmt"

	sdk "github.com/beamfall/plugin-sdk"
)

// ErrCredentialRefConflict refuses an install whose server setup credential
// ref another plugin already claims (CORE-4277).
var ErrCredentialRefConflict = errors.New("credential-ref-conflict")

// scopeSetupCredentialRefs scopes each server-scope setup credential ref to
// its plugin, as scopeBundleCredentialRefs does for AuthRefs: a setup ref that
// names one of the plugin's own scraper refs then names the same store entry,
// and no plugin can name another's. Library-scope refs stay as declared.
func scopeSetupCredentialRefs(bundle *Bundle) {
	for t := range bundle.LibraryTypes {
		fields := bundle.LibraryTypes[t].Setup.Fields
		for f := range fields {
			cred := fields[f].Credential
			if cred == nil || cred.EffectiveScope() != sdk.CredentialScopeServer || cred.Ref == "" {
				continue
			}
			scoped := *cred
			scoped.Ref = ScopedCredentialRef(bundle.ID, cred.Ref)
			fields[f].Credential = &scoped
		}
	}
}

// setupCredentialRef is one declared server setup credential ref.
type setupCredentialRef struct {
	libraryType string
	field       string
	ref         string
}

// serverSetupCredentialRefs lists bundle's server setup credential refs as
// declared (unscoped).
func serverSetupCredentialRefs(bundle Bundle) []setupCredentialRef {
	var refs []setupCredentialRef
	for _, spec := range bundle.LibraryTypes {
		for _, field := range spec.Setup.Fields {
			if cred := field.Credential; cred != nil && cred.EffectiveScope() == sdk.CredentialScopeServer && cred.Ref != "" {
				refs = append(refs, setupCredentialRef{libraryType: spec.ID, field: field.Name, ref: cred.Ref})
			}
		}
	}
	return refs
}

// claimedCredentialRefs is every credential ref bundle declares, unscoped:
// scraper AuthRefs, ClientAuth refs, login secret refs, importer credential
// refs and server setup refs.
func claimedCredentialRefs(bundle Bundle) map[string]bool {
	claimed := map[string]bool{}
	for _, scraper := range bundle.Scrapers {
		claimed[scraper.AuthRef] = true
		if scraper.ClientAuth != nil {
			claimed[scraper.ClientAuth.AuthRef] = true
		}
		if scraper.Login != nil {
			for _, ref := range scraper.Login.SecretFields {
				claimed[ref] = true
			}
		}
	}
	for _, importer := range bundle.Importers {
		claimed[importer.CredentialRef] = true
	}
	for _, ref := range serverSetupCredentialRefs(bundle) {
		claimed[ref.ref] = true
	}
	delete(claimed, "")
	return claimed
}

// validateSetupCredentialRefClaims refuses a server setup credential ref that
// a different plugin claims, where at least one of the two plugins is staged:
// one store name then means two things to the owner. An executable-owned
// plugin also claims its executableRefs, the refs its compiled hooks read
// (CORE-4278). The executable-owned set is not checked against itself, as in
// validateInventoryAdditions.
func validateSetupCredentialRefClaims(executable, staged []Bundle, executableRefs map[ID][]string) error {
	type member struct {
		bundle Bundle
		staged bool
	}
	members := make([]member, 0, len(executable)+len(staged))
	for _, bundle := range executable {
		members = append(members, member{bundle: bundle})
	}
	for _, bundle := range staged {
		members = append(members, member{bundle: bundle, staged: true})
	}
	claims := make([]map[string]bool, len(members))
	for i, m := range members {
		claims[i] = claimedCredentialRefs(m.bundle)
		if !m.staged {
			for _, ref := range executableRefs[m.bundle.ID] {
				if ref != "" {
					claims[i][ref] = true
				}
			}
		}
	}
	for _, declaring := range members {
		for _, ref := range serverSetupCredentialRefs(declaring.bundle) {
			for j, other := range members {
				if other.bundle.ID == declaring.bundle.ID || (!declaring.staged && !other.staged) || !claims[j][ref.ref] {
					continue
				}
				return fmt.Errorf("%w: plugin %s library type %s field %s credential ref %q is claimed by plugin %s",
					ErrCredentialRefConflict, declaring.bundle.ID, ref.libraryType, ref.field, ref.ref, other.bundle.ID)
			}
		}
	}
	return nil
}
