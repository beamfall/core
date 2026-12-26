package plugin

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const pluginCredentialRefPrefix = "bfplugin-"

// ScopedCredentialRef binds a manifest-declared local credential name to its
// plugin using a portable filename. Invalid, traversal-shaped, or already-
// scoped input fails closed as the empty string.
func ScopedCredentialRef(pluginID ID, ref string) string {
	if !slugPattern.MatchString(string(pluginID)) || !validPortableCredentialName(ref) {
		return ""
	}
	pluginPart := hex.EncodeToString([]byte(pluginID))
	refPart := hex.EncodeToString([]byte(ref))
	result := pluginCredentialRefPrefix + pluginPart + "-" + refPart
	if len(result) > 255 {
		return ""
	}
	return result
}

// ParseScopedCredentialRef reverses ScopedCredentialRef for diagnostics and
// secure-store migrations. It rejects malformed or non-canonical encodings.
func ParseScopedCredentialRef(scoped string) (ID, string, error) {
	encoded, ok := strings.CutPrefix(scoped, pluginCredentialRefPrefix)
	if !ok {
		return "", "", errors.New("plugin credential ref is not scoped")
	}
	pluginHex, refHex, ok := strings.Cut(encoded, "-")
	if !ok || pluginHex == "" || refHex == "" {
		return "", "", errors.New("plugin credential ref has invalid encoding")
	}
	pluginBytes, err := hex.DecodeString(pluginHex)
	if err != nil {
		return "", "", errors.New("plugin credential ref has invalid plugin encoding")
	}
	refBytes, err := hex.DecodeString(refHex)
	if err != nil {
		return "", "", errors.New("plugin credential ref has invalid local-name encoding")
	}
	pluginID := ID(pluginBytes)
	ref := string(refBytes)
	if ScopedCredentialRef(pluginID, ref) != scoped {
		return "", "", errors.New("plugin credential ref is not canonical")
	}
	return pluginID, ref, nil
}

func validPortableCredentialName(ref string) bool {
	if ref == "" || strings.HasPrefix(ref, pluginCredentialRefPrefix) {
		return false
	}
	if ref == "." || ref == ".." || strings.HasPrefix(ref, ".") {
		return false
	}
	if strings.HasSuffix(ref, ".") || strings.HasSuffix(ref, " ") {
		return false
	}
	for _, r := range ref {
		if r < 0x20 || r > 0x7e || strings.ContainsRune(`<>:"/\\|?*`, r) {
			return false
		}
	}
	base, _, _ := strings.Cut(ref, ".")
	upper := strings.ToUpper(base)
	if upper == "CON" || upper == "PRN" || upper == "AUX" || upper == "NUL" {
		return false
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) && upper[3] >= '1' && upper[3] <= '9' {
		return false
	}
	return true
}

func validateBundleCredentialRefs(bundle Bundle) error {
	for _, scraper := range bundle.Scrapers {
		if scraper.AuthRef != "" && !validPortableCredentialName(scraper.AuthRef) {
			return fmt.Errorf("plugin %s scraper %s has invalid credential ref %q", bundle.ID, scraper.ID, scraper.AuthRef)
		}
		if scraper.ClientAuth != nil && !validPortableCredentialName(scraper.ClientAuth.AuthRef) {
			return fmt.Errorf("plugin %s scraper %s has invalid client credential ref %q", bundle.ID, scraper.ID, scraper.ClientAuth.AuthRef)
		}
		if scraper.Login != nil {
			for field, ref := range scraper.Login.SecretFields {
				if !validPortableCredentialName(ref) {
					return fmt.Errorf("plugin %s scraper %s login field %s has invalid credential ref %q", bundle.ID, scraper.ID, field, ref)
				}
			}
		}
	}
	for _, importer := range bundle.Importers {
		if importer.CredentialRef != "" && !validPortableCredentialName(importer.CredentialRef) {
			return fmt.Errorf("plugin %s importer %s has invalid credential ref %q", bundle.ID, importer.ID, importer.CredentialRef)
		}
	}
	return nil
}

func scopeBundleCredentialRefs(bundle *Bundle) {
	for i := range bundle.Scrapers {
		if bundle.Scrapers[i].AuthRef != "" {
			bundle.Scrapers[i].AuthRef = ScopedCredentialRef(bundle.ID, bundle.Scrapers[i].AuthRef)
		}
		// The personal key is scoped the same way, so one plugin can never
		// name another plugin's secret (CORE-4265).
		if client := bundle.Scrapers[i].ClientAuth; client != nil {
			scoped := *client
			scoped.AuthRef = ScopedCredentialRef(bundle.ID, client.AuthRef)
			bundle.Scrapers[i].ClientAuth = &scoped
		}
		if login := bundle.Scrapers[i].Login; login != nil && len(login.SecretFields) > 0 {
			scopedLogin := *login
			scopedFields := make(map[string]string, len(login.SecretFields))
			for field, ref := range login.SecretFields {
				if ref == "" {
					continue
				}
				scopedFields[field] = ScopedCredentialRef(bundle.ID, ref)
			}
			scopedLogin.SecretFields = scopedFields
			bundle.Scrapers[i].Login = &scopedLogin
		}
	}
	for i := range bundle.Importers {
		if bundle.Importers[i].CredentialRef != "" {
			bundle.Importers[i].CredentialRef = ScopedCredentialRef(bundle.ID, bundle.Importers[i].CredentialRef)
		}
	}
}

// credentialConfigTokens are the slug words that name a secret. ConfigFields
// persist in Core operational config, so a field carrying one of them would
// store a credential in plaintext (invariant 5); secrets use AuthRef or the
// plugin-scoped secret seam instead.
var credentialConfigTokens = map[string]bool{
	"password": true, "passwd": true, "passphrase": true, "pwd": true,
	"secret": true, "secrets": true, "token": true, "tokens": true,
	"credential": true, "credentials": true, "auth": true, "authorization": true,
	"bearer": true, "cookie": true, "apikey": true,
}

// credentialKeyQualifiers name a secret when they precede a "key" word, as in
// "api-key" or "private-key". A bare "key" ("sort-key") is ordinary config.
var credentialKeyQualifiers = map[string]bool{
	"api": true, "private": true, "access": true, "secret": true,
	"client": true, "auth": true, "signing": true, "encryption": true,
}

// credentialShapedConfigField reports whether a config field slug names a
// secret, either as a whole word or a joined suffix ("adminpassword").
func credentialShapedConfigField(name string) bool {
	words := strings.Split(name, "-")
	for i, word := range words {
		if credentialConfigTokens[word] {
			return true
		}
		for _, suffix := range []string{"password", "passwd", "secret", "token", "apikey", "credential", "credentials"} {
			if strings.HasSuffix(word, suffix) {
				return true
			}
		}
		if word == "key" && i > 0 && credentialKeyQualifiers[words[i-1]] {
			return true
		}
	}
	return false
}
