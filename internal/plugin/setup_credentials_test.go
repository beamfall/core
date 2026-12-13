package plugin

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/beamfall/plugin-sdk"
)

// setupCredentialFeedType is the SDK vectors' base: a valid feed Library type
// the vector fields are appended to.
func setupCredentialFeedType() sdk.LibraryTypeSpec {
	return sdk.LibraryTypeSpec{
		ID:          "podcasts",
		DisplayName: L("Podcasts"),
		Description: L("Shows you follow by feed."),
		Icon:        "mic",
		Group:       sdk.LibraryGroupRemote,
		Setup: sdk.LibrarySetupSpec{
			Kind:    sdk.LibrarySetupFeed,
			Folders: sdk.LibraryFolderRange{Min: 1, Max: 1},
			Fields: []sdk.LibrarySetupField{
				{Name: "feeds", Type: sdk.SetupFieldURLList, Label: L("Feed addresses"), MaxItems: 50},
			},
		},
	}
}

func serverSetupField(name, ref string) sdk.LibrarySetupField {
	return sdk.LibrarySetupField{
		Name: name, Type: sdk.SetupFieldSecret, Label: L("Key"), Secret: true,
		Credential: &sdk.SetupCredential{
			Ref: ref, Scope: sdk.CredentialScopeServer,
			SignupURL: "https://keys.example/signup", SignupLabel: L("Get a key"),
			Degraded: L("Search works without it."),
		},
	}
}

func setupCredentialBundle(id string, fields ...sdk.LibrarySetupField) Bundle {
	bundle := inventoryBundle(id)
	spec := setupCredentialFeedType()
	spec.Setup.Fields = append(spec.Setup.Fields, fields...)
	bundle.LibraryTypes = []sdk.LibraryTypeSpec{spec}
	return bundle
}

// sdkSetupCredentialVectorsPath finds the vectors in the plugin-sdk module
// core builds against, so core and the SDK run one corpus (CORE-4277).
func sdkSetupCredentialVectorsPath(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/beamfall/plugin-sdk")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("locate plugin-sdk module: %v", err)
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		t.Fatal("plugin-sdk module has no directory")
	}
	return filepath.Join(dir, "contracts", "library-setup-credential", "v1", "vectors.json")
}

// TestSetupCredentialSDKVectorsThroughCoreValidate runs the SDK's shared
// Credential declaration vectors through core's Validate: core admits what the
// SDK admits and refuses with the same SetupCredentialError code.
func TestSetupCredentialSDKVectorsThroughCoreValidate(t *testing.T) {
	raw, err := os.ReadFile(sdkSetupCredentialVectorsPath(t)) // #nosec G304 -- the pinned plugin-sdk module's contract file.
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		SchemaVersion int `json:"schemaVersion"`
		Vectors       []struct {
			Name   string                  `json:"name"`
			Fields []sdk.LibrarySetupField `json:"fields"`
			Expect struct {
				Code string `json:"code"`
			} `json:"expect"`
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.SchemaVersion != 1 || len(doc.Vectors) == 0 {
		t.Fatalf("vectors: schemaVersion %d with %d vectors", doc.SchemaVersion, len(doc.Vectors))
	}
	for _, vector := range doc.Vectors {
		t.Run(vector.Name, func(t *testing.T) {
			bundle := setupCredentialBundle("smoke", vector.Fields...)
			err := Validate(bundle)
			if vector.Expect.Code == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				if _, err := NewRegistry([]Bundle{bundle}); err != nil {
					t.Fatalf("NewRegistry: %v", err)
				}
				return
			}
			var refusal *sdk.SetupCredentialError
			if !errors.As(err, &refusal) || refusal.Code != vector.Expect.Code {
				t.Fatalf("Validate = %v, want SetupCredentialError %q", err, vector.Expect.Code)
			}
		})
	}
}

// TestRegistryScopesServerSetupCredentialRefs: a server setup ref is scoped to
// its plugin like an AuthRef, so the same local name as the plugin's scraper
// AuthRef names one store entry; library-scope refs and the caller's bundle
// are left alone.
func TestRegistryScopesServerSetupCredentialRefs(t *testing.T) {
	bundle := setupCredentialBundle("smoke", serverSetupField("api-key", "smoke-key"))
	bundle.Scrapers = []ScraperSpec{{ID: "directory", DisplayName: L("Directory"), Kind: "http-json", Endpoint: "https://directory.example", LookupTemplate: "/entries/{id}", AuthRef: "smoke-key", AuthStyle: "query:key"}}
	library := sdk.LibrarySetupField{Name: "token", Type: sdk.SetupFieldSecret, Label: L("Token"), Secret: true,
		Credential: &sdk.SetupCredential{Ref: "local-token", Degraded: L("Private feeds stay hidden.")}}
	bundle.LibraryTypes[0].Setup.Fields = append(bundle.LibraryTypes[0].Setup.Fields, library)
	registry, err := NewRegistry([]Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := registry.Bundle("smoke")
	if !ok {
		t.Fatal("bundle missing")
	}
	fields := got.LibraryTypes[0].Setup.Fields
	want := ScopedCredentialRef("smoke", "smoke-key")
	if fields[1].Credential.Ref != want || got.Scrapers[0].AuthRef != want {
		t.Fatalf("setup ref = %q, scraper ref = %q, want both %q", fields[1].Credential.Ref, got.Scrapers[0].AuthRef, want)
	}
	if fields[2].Credential.Ref != "local-token" {
		t.Fatalf("library-scope ref = %q, want it unscoped", fields[2].Credential.Ref)
	}
	if bundle.LibraryTypes[0].Setup.Fields[1].Credential.Ref != "smoke-key" {
		t.Fatal("scoping mutated the caller's bundle")
	}
}

// TestInventoryRefusesSetupCredentialRefClaimedByAnotherPlugin: a staged
// plugin's server setup ref that another plugin already claims, as a scraper
// AuthRef, ClientAuth ref, login secret ref, importer credential ref or setup
// ref, is refused at install with credential-ref-conflict. The plugin's own
// refs, and a ref no one else claims, install.
func TestInventoryRefusesSetupCredentialRefClaimedByAnotherPlugin(t *testing.T) {
	const ref = "shared-key"
	scraper := func(id string) ScraperSpec {
		return ScraperSpec{ID: id, DisplayName: L("Directory"), Kind: "http-json", Endpoint: "https://directory.example", LookupTemplate: "/entries/{id}"}
	}
	claimants := map[string]func(*Bundle){
		"scraper auth ref": func(b *Bundle) {
			s := scraper("one")
			s.AuthRef, s.AuthStyle = ref, "query:key"
			b.Scrapers = []ScraperSpec{s}
		},
		"client auth ref": func(b *Bundle) {
			s := scraper("one")
			s.AuthRef, s.AuthStyle = "own-key", "query:key"
			s.ClientAuth = &ClientAuthSpec{AuthRef: ref, AuthStyle: "query:client_key"}
			b.Scrapers = []ScraperSpec{s}
		},
		"importer credential ref": func(b *Bundle) {
			b.Importers = []ImporterSpec{{ID: "import", DisplayName: L("Import"), Categories: []string{"watch-state"}, Input: "credentials", Conflict: "additive", CredentialRef: ref}}
		},
		"setup ref": func(b *Bundle) {
			*b = setupCredentialBundle(string(b.ID), serverSetupField("api-key", ref))
		},
	}
	for name, claim := range claimants {
		t.Run(name, func(t *testing.T) {
			owner := inventoryBundle("owner")
			claim(&owner)
			if err := Validate(owner); err != nil {
				t.Fatalf("claimant fixture invalid: %v", err)
			}
			for _, executable := range []bool{true, false} {
				dir := t.TempDir()
				compiled := []Bundle{inventoryBundle("compiled")}
				if executable {
					compiled = append(compiled, owner)
				}
				inventory, err := OpenInventory(dir, compiled)
				if err != nil {
					t.Fatal(err)
				}
				if !executable {
					stageSetupCredentialBundle(t, inventory, owner, nil)
				}
				candidate := setupCredentialBundle("candidate", serverSetupField("api-key", ref))
				stageSetupCredentialBundle(t, inventory, candidate, ErrCredentialRefConflict)
			}
		})
	}
	t.Run("own and unclaimed refs install", func(t *testing.T) {
		inventory, err := OpenInventory(t.TempDir(), []Bundle{inventoryBundle("compiled")})
		if err != nil {
			t.Fatal(err)
		}
		candidate := setupCredentialBundle("candidate", serverSetupField("api-key", ref))
		candidate.Scrapers = []ScraperSpec{{ID: "one", DisplayName: L("Directory"), Kind: "http-json", Endpoint: "https://directory.example", LookupTemplate: "/entries/{id}", AuthRef: ref, AuthStyle: "query:key"}}
		stageSetupCredentialBundle(t, inventory, candidate, nil)
	})
}

func stageSetupCredentialBundle(t *testing.T, inventory *Inventory, bundle Bundle, want error) {
	t.Helper()
	_, err := inventory.Stage(sideloadRequest(t, bundle, inventoryArtifact(t, bundle)))
	switch {
	case want == nil && err != nil:
		t.Fatalf("Stage(%s): %v", bundle.ID, err)
	case want != nil && !errors.Is(err, want):
		t.Fatalf("Stage(%s) = %v, want %v", bundle.ID, err, want)
	case want != nil && !strings.Contains(err.Error(), "credential-ref-conflict"):
		t.Fatalf("Stage(%s) = %v, want the credential-ref-conflict code", bundle.ID, err)
	}
}

// A compiled hook's scrobble adapter refs are claims of the executable plugin
// that owns the hook: another plugin's server setup ref may not name one, and
// a last-good inventory holding such a clash does not open (CORE-4278).
func TestInventoryRefusesSetupCredentialRefClaimedByExecutableHook(t *testing.T) {
	const ref = "trakt-client-id"
	hookRefs := WithExecutableCredentialRefs(map[ID][]string{"compiled": {ref}})
	inventory, err := OpenInventory(t.TempDir(), []Bundle{inventoryBundle("compiled")}, hookRefs)
	if err != nil {
		t.Fatal(err)
	}
	stageSetupCredentialBundle(t, inventory, setupCredentialBundle("candidate", serverSetupField("api-key", ref)), ErrCredentialRefConflict)

	dir := t.TempDir()
	staged, err := OpenInventory(dir, []Bundle{inventoryBundle("compiled")})
	if err != nil {
		t.Fatal(err)
	}
	stageSetupCredentialBundle(t, staged, setupCredentialBundle("candidate", serverSetupField("api-key", ref)), nil)
	if _, _, err := staged.Apply(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenInventory(dir, []Bundle{inventoryBundle("compiled")}, hookRefs); !errors.Is(err, ErrCredentialRefConflict) {
		t.Fatalf("OpenInventory over a clashing last-good error = %v, want %v", err, ErrCredentialRefConflict)
	}

	t.Run("the owning plugin and unclaimed refs install", func(t *testing.T) {
		owner := setupCredentialBundle("compiled", serverSetupField("api-key", ref))
		inventory, err := OpenInventory(t.TempDir(), []Bundle{owner}, hookRefs)
		if err != nil {
			t.Fatal(err)
		}
		stageSetupCredentialBundle(t, inventory, setupCredentialBundle("candidate", serverSetupField("api-key", "other-client-id")), nil)
	})
}
