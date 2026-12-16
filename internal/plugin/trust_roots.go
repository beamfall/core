package plugin

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/beamfall/core/internal/signatureagility"
)

const (
	// DefaultOfficialRegistryID is the seeded registry identifier when release
	// or operator-supplied official registry trust roots are present.
	DefaultOfficialRegistryID = "beamfall-official"
	// DefaultOfficialRegistryName is the display name for the official registry.
	DefaultOfficialRegistryName = "Beamfall Official"
	// DefaultOfficialRegistryBaseURL is the base URL for the official registry.
	DefaultOfficialRegistryBaseURL = "https://registry.beamfall.com"
	// EnvPluginTrustRootsFile overrides compiled-in official trust roots from
	// a JSON file path (intended for staging, air-gapped, or E2E verification).
	EnvPluginTrustRootsFile = "BEAMFALL_PLUGIN_TRUST_ROOTS_FILE"
)

// officialTrustRootsJSON may be injected at release build time via -ldflags
// "-X github.com/beamfall/core/internal/plugin.officialTrustRootsJSON=...".
var officialTrustRootsJSON string

type trustRootsDocument struct {
	MLDSA65                map[string]string           `json:"mlDsa65"`
	Authors                map[string]string           `json:"authors"`
	Registries             map[string]registryTrustDoc `json:"registries"`
	FirstPartyAuthorKeyIDs []string                    `json:"firstPartyAuthorKeyIDs"`
}

type registryTrustDoc struct {
	PublicKey      string   `json:"publicKey"`
	ChecksVersions []string `json:"checksVersions"`
}

// ParseTrustRootsJSON strictly parses JSON trust roots (rejecting duplicate
// keys, unknown fields, explicit null sections, trailing JSON, malformed
// Ed25519 public keys, registry roots without exactly 1 checksVersion, and
// firstPartyAuthorKeyIDs entries missing from authors). An empty JSON object
// `{}` yields an empty PluginTrustRoots.
func ParseTrustRootsJSON(raw []byte) (PluginTrustRoots, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return PluginTrustRoots{}, errors.New("plugin trust roots must be a JSON object")
	}
	if err := RejectDuplicateJSONKeys(raw); err != nil {
		return PluginTrustRoots{}, fmt.Errorf("plugin trust roots: %w", err)
	}
	if err := rejectNullTrustRootFields(raw); err != nil {
		return PluginTrustRoots{}, err
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var doc trustRootsDocument
	if err := dec.Decode(&doc); err != nil {
		return PluginTrustRoots{}, fmt.Errorf("decode plugin trust roots: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return PluginTrustRoots{}, errors.New("plugin trust roots have trailing JSON")
	}

	var out PluginTrustRoots
	if len(doc.Authors) > 0 {
		out.Authors = make(map[string]ed25519.PublicKey, len(doc.Authors))
		for kid, encoded := range doc.Authors {
			if kid == "" || strings.TrimSpace(kid) != kid {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots author key ID %q must be non-empty without surrounding whitespace", kid)
			}
			if encoded == "" || strings.TrimSpace(encoded) != encoded {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots author key %q must be non-empty without surrounding whitespace", kid)
			}
			pub, err := decodeEd25519PublicKey(encoded)
			if err != nil {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots author key %q: %w", kid, err)
			}
			out.Authors[kid] = pub
		}
	}

	if len(doc.Registries) > 0 {
		out.Registries = make(map[string]RegistryTrustRoot, len(doc.Registries))
		out.ChecksVersions = make(map[string]struct{}, len(doc.Registries))
		for kid, reg := range doc.Registries {
			if kid == "" || strings.TrimSpace(kid) != kid {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots registry key ID %q must be non-empty without surrounding whitespace", kid)
			}
			if reg.PublicKey == "" || strings.TrimSpace(reg.PublicKey) != reg.PublicKey {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots registry %q publicKey must be non-empty without surrounding whitespace", kid)
			}
			pub, err := decodeEd25519PublicKey(reg.PublicKey)
			if err != nil {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots registry %q publicKey: %w", kid, err)
			}
			// Match AssessArtifactTrust's v1 countersignature requirement: each
			// registry root must bind exactly one checks version.
			if len(reg.ChecksVersions) != 1 {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots registry %q must declare exactly 1 checksVersion, got %d", kid, len(reg.ChecksVersions))
			}
			ver := reg.ChecksVersions[0]
			if ver == "" || strings.TrimSpace(ver) != ver {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots registry %q checksVersion %q must be non-empty without surrounding whitespace", kid, ver)
			}
			out.Registries[kid] = RegistryTrustRoot{
				PublicKey:      pub,
				ChecksVersions: map[string]struct{}{ver: {}},
			}
			out.ChecksVersions[ver] = struct{}{}
		}
	}

	if doc.MLDSA65 != nil {
		out.MLDSA65 = make(map[string]*mldsa.PublicKey, len(doc.MLDSA65))
		for name, encoded := range doc.MLDSA65 {
			role, id, _ := strings.Cut(name, ":")
			paired := role == "author" && out.Authors[id] != nil ||
				role == "registry" && out.Registries[id].PublicKey != nil
			if !paired {
				return PluginTrustRoots{}, fmt.Errorf("unpaired ML-DSA-65 key %q", name)
			}
			// Reserve space for the longer revocation signing role.
			checkID := name
			if role == "registry" {
				checkID = "revocations:" + id
			}
			if _, err := signatureagility.SigningInput(signatureagility.DomainPluginArtifact, signatureagility.AlgorithmMLDSA65, checkID, nil); err != nil {
				return PluginTrustRoots{}, err
			}
			raw, err := base64.RawURLEncoding.DecodeString(encoded)
			if err != nil || base64.RawURLEncoding.EncodeToString(raw) != encoded {
				return PluginTrustRoots{}, fmt.Errorf("invalid ML-DSA-65 encoding for %q", name)
			}
			key, err := mldsa.NewPublicKey(mldsa.MLDSA65(), raw)
			if err != nil {
				return PluginTrustRoots{}, fmt.Errorf("invalid ML-DSA-65 key %q: %w", name, err)
			}
			out.MLDSA65[name] = key
		}
	}
	if len(doc.FirstPartyAuthorKeyIDs) > 0 {
		out.FirstPartyAuthorKeyIDs = make(map[string]struct{}, len(doc.FirstPartyAuthorKeyIDs))
		for _, kid := range doc.FirstPartyAuthorKeyIDs {
			if kid == "" || strings.TrimSpace(kid) != kid {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots firstPartyAuthorKeyIDs entry %q must be non-empty without surrounding whitespace", kid)
			}
			if _, dup := out.FirstPartyAuthorKeyIDs[kid]; dup {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots duplicate firstPartyAuthorKeyIDs entry %q", kid)
			}
			if _, ok := out.Authors[kid]; !ok {
				return PluginTrustRoots{}, fmt.Errorf("plugin trust roots firstPartyAuthorKeyIDs entry %q is missing from authors", kid)
			}
			out.FirstPartyAuthorKeyIDs[kid] = struct{}{}
		}
	}

	return out, nil
}

func rejectNullTrustRootFields(raw []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return fmt.Errorf("decode plugin trust roots: %w", err)
	}
	for field := range top {
		if strings.EqualFold(field, "mlDsa65") && field != "mlDsa65" {
			return errors.New("plugin trust roots require exact mlDsa65 spelling")
		}
	}
	for _, field := range []string{"authors", "registries", "firstPartyAuthorKeyIDs", "mlDsa65"} {
		if val, ok := top[field]; ok && bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
			return fmt.Errorf("plugin trust roots field %q must not be null", field)
		}
	}
	if regsRaw, ok := top["registries"]; ok {
		var regs map[string]json.RawMessage
		if err := json.Unmarshal(regsRaw, &regs); err != nil {
			return fmt.Errorf("decode plugin trust roots registries: %w", err)
		}
		for kid, entryRaw := range regs {
			trimmed := bytes.TrimSpace(entryRaw)
			if len(trimmed) == 0 || trimmed[0] != '{' {
				return fmt.Errorf("plugin trust roots registry %q must be a JSON object", kid)
			}
			var entry map[string]json.RawMessage
			if err := json.Unmarshal(entryRaw, &entry); err != nil {
				return fmt.Errorf("decode plugin trust roots registry %q: %w", kid, err)
			}
			for _, field := range []string{"publicKey", "checksVersions"} {
				if val, present := entry[field]; present && bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
					return fmt.Errorf("plugin trust roots registry %q field %q must not be null", kid, field)
				}
			}
		}
	}
	if authRaw, ok := top["authors"]; ok {
		var auth map[string]json.RawMessage
		if err := json.Unmarshal(authRaw, &auth); err != nil {
			return fmt.Errorf("decode plugin trust roots authors: %w", err)
		}
		for kid, val := range auth {
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				return fmt.Errorf("plugin trust roots author key %q must not be null", kid)
			}
		}
	}
	return nil
}

// LoadTrustRootsFile reads and strictly parses a JSON trust roots document.
func LoadTrustRootsFile(path string) (PluginTrustRoots, error) {
	if strings.TrimSpace(path) == "" {
		return PluginTrustRoots{}, errors.New("plugin trust roots file path is empty")
	}
	raw, err := os.ReadFile(path) // #nosec G304,G703 -- explicit operator/test file override path.
	if err != nil {
		return PluginTrustRoots{}, fmt.Errorf("read plugin trust roots file %q: %w", path, err)
	}
	roots, err := ParseTrustRootsJSON(raw)
	if err != nil {
		return PluginTrustRoots{}, fmt.Errorf("parse plugin trust roots file %q: %w", path, err)
	}
	return roots, nil
}

// OfficialTrustRoots returns the compiled-in official trust roots injected via
// ldflags, or empty PluginTrustRoots{} when unset (development/test builds).
func OfficialTrustRoots() (PluginTrustRoots, error) {
	if strings.TrimSpace(officialTrustRootsJSON) == "" {
		return PluginTrustRoots{}, nil
	}
	return ParseTrustRootsJSON([]byte(officialTrustRootsJSON))
}

// DefaultTrustRoots loads trust roots from BEAMFALL_PLUGIN_TRUST_ROOTS_FILE if
// set (failing loudly on error), or otherwise returns OfficialTrustRoots().
func DefaultTrustRoots() (PluginTrustRoots, error) {
	if path := strings.TrimSpace(os.Getenv(EnvPluginTrustRootsFile)); path != "" {
		return LoadTrustRootsFile(path)
	}
	return OfficialTrustRoots()
}

// DefaultRegistryConfig returns the initial registry configuration when no
// registries.json exists yet. When release/operator registry trust roots are
// present, it seeds the official registry with third-party and unsigned
// overrides disabled; when roots are empty, it returns an empty registry list
// so dev and test builds stay fail-closed with zero unexpected network calls.
func DefaultRegistryConfig(roots PluginTrustRoots) RegistryConfig {
	cfg := RegistryConfig{
		SchemaVersion: registryConfigSchemaVersion,
		Registries:    []RegistrySource{},
	}
	if len(roots.Registries) == 0 {
		return cfg
	}
	pubKeys := make(map[string]string, len(roots.Registries))
	for kid, root := range roots.Registries {
		if len(root.PublicKey) == ed25519.PublicKeySize {
			pubKeys[kid] = base64.RawURLEncoding.EncodeToString(root.PublicKey)
		}
	}
	cfg.Registries = []RegistrySource{{
		ID:              DefaultOfficialRegistryID,
		Name:            DefaultOfficialRegistryName,
		BaseURL:         DefaultOfficialRegistryBaseURL,
		CatalogURL:      CatalogURL,
		RevocationsURL:  RevocationsURL,
		PublicKeys:      pubKeys,
		AllowThirdParty: false,
		AllowUnsigned:   false,
		Enabled:         true,
	}}
	return cfg
}
