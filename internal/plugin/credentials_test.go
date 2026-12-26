package plugin

import (
	"slices"
	"testing"

	sdk "github.com/beamfall/plugin-sdk"
)

func TestLoginSecretFieldsValidatedAndScoped(t *testing.T) {
	bundle := inventoryBundle("tvdb-addon")
	bundle.Scrapers = []sdk.ScraperSpec{{
		ID:             "tvdb",
		Kind:           "http-json",
		Endpoint:       "https://api.example.test",
		AuthRef:        "subscriber-pin",
		AuthStyle:      "login-bearer",
		LookupTemplate: "/series/{id}",
		Login: &sdk.LoginSpec{
			Path:        "/login",
			SecretField: "pin",
			TokenPath:   "data.token",
			SecretFields: map[string]string{
				"apikey": "project-key",
			},
		},
	}}

	if err := validateBundleCredentialRefs(bundle); err != nil {
		t.Fatalf("validateBundleCredentialRefs valid = %v", err)
	}

	scoped := bundle
	scoped.Scrapers = slices.Clone(bundle.Scrapers)
	scopeBundleCredentialRefs(&scoped)
	gotRef := scoped.Scrapers[0].Login.SecretFields["apikey"]
	wantRef := ScopedCredentialRef(bundle.ID, "project-key")
	if gotRef == "" || gotRef != wantRef {
		t.Fatalf("scoped SecretFields[apikey] = %q, want %q", gotRef, wantRef)
	}
	// Original map must not be mutated.
	if bundle.Scrapers[0].Login.SecretFields["apikey"] != "project-key" {
		t.Fatalf("original SecretFields mutated to %q", bundle.Scrapers[0].Login.SecretFields["apikey"])
	}

	// Traversal / invalid / already-scoped refs must be rejected.
	for _, badRef := range []string{"", "../secret", "bfplugin-other-key", ".hidden"} {
		bad := bundle
		bad.Scrapers = []sdk.ScraperSpec{{
			ID:        "tvdb",
			Kind:      "http-json",
			Endpoint:  "https://api.example.test",
			AuthRef:   "subscriber-pin",
			AuthStyle: "login-bearer",
			Login: &sdk.LoginSpec{
				Path:        "/login",
				SecretField: "pin",
				TokenPath:   "data.token",
				SecretFields: map[string]string{
					"apikey": badRef,
				},
			},
		}}
		if err := validateBundleCredentialRefs(bad); err == nil {
			t.Fatalf("validateBundleCredentialRefs(%q) succeeded, want error", badRef)
		}
	}
}
