package plugin

import "testing"

// GCR-008-C (invariant 5): ConfigFields persist in Core operational config, so a
// plugin must not be able to declare a credential-shaped field there. Secrets
// go through AuthRef or the plugin-scoped secret seam (0600 secure store).
func TestValidateRefusesCredentialShapedConfigFields(t *testing.T) {
	for _, name := range []string{
		"password", "admin-password", "passwd", "passphrase", "pwd",
		"secret", "client-secret", "token", "access-token", "refresh-token",
		"api-key", "apikey", "private-key", "access-key", "secret-key",
		"credential", "credentials", "auth", "authorization", "bearer",
		"adminpassword", "accesstoken", "clientsecret", "session-cookie",
	} {
		bundle := validBundle()
		bundle.ConfigFields = []ConfigFieldSpec{{Name: name, Type: "text", Label: L("Field")}}
		if err := Validate(bundle); err == nil {
			t.Errorf("config field %q: a credential-shaped field would persist in plaintext config", name)
		}
	}
}

func TestValidateAcceptsOrdinaryConfigFields(t *testing.T) {
	for _, name := range []string{
		"region", "language", "metadata-language", "mode", "dry-run",
		"sort-key", "keyboard-layout", "authors-first", "passes", "key-art-slot",
	} {
		bundle := validBundle()
		bundle.ConfigFields = []ConfigFieldSpec{{Name: name, Type: "text", Label: L("Field")}}
		if err := Validate(bundle); err != nil {
			t.Errorf("config field %q refused: %v", name, err)
		}
	}
}
