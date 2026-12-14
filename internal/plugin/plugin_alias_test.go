package plugin

import (
	"context"
	"crypto/ed25519"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCanonicalIDResolvesLegacyFamilyArchiveAlias(t *testing.T) {
	if got := CanonicalID("familyarchive"); got != "archive" {
		t.Fatalf("CanonicalID(familyarchive) = %q, want archive", got)
	}
	if got := CanonicalID("archive"); got != "archive" {
		t.Fatalf("CanonicalID(archive) = %q, want archive", got)
	}
	if got := CanonicalID("music"); got != "music" {
		t.Fatalf("CanonicalID(music) = %q, want music", got)
	}
	wantAliases := []ID{"archive", "familyarchive"}
	if got := IDAliases("archive"); !reflect.DeepEqual(got, wantAliases) {
		t.Fatalf("IDAliases(archive) = %v, want %v", got, wantAliases)
	}
	if got := IDAliases("familyarchive"); !reflect.DeepEqual(got, wantAliases) {
		t.Fatalf("IDAliases(familyarchive) = %v, want %v", got, wantAliases)
	}
}

func TestRegistryResolvesLegacyFamilyArchiveAlias(t *testing.T) {
	registry, err := NewBuiltinRegistry([]Bundle{{
		ID:          "archive",
		Version:     "0.2.0",
		SDKFloor:    "0.7.1",
		SDKCeiling:  "0.7.1",
		DisplayName: L("Archive"),
		MediaLabel:  L("Video"),
		Layouts:     []LayoutSpec{{ID: "home", Role: "browse"}},
	}})
	if err != nil {
		t.Fatalf("NewBuiltinRegistry: %v", err)
	}
	bundle, ok := registry.Bundle("familyarchive")
	if !ok || bundle.ID != "archive" {
		t.Fatalf("Bundle(familyarchive) = (%q, %t), want (archive, true)", bundle.ID, ok)
	}
	standing, ok := registry.Standing("familyarchive")
	if !ok || standing.Provenance != ProvenanceFirstParty || standing.TrustState != PluginTrusted {
		t.Fatalf("Standing(familyarchive) = (%+v, %t), want FirstParty/Trusted", standing, ok)
	}
	if !registry.Builtin("familyarchive") {
		t.Fatal("Builtin(familyarchive) = false, want true")
	}
	if !registry.IsOfficialSigned("familyarchive") {
		t.Fatal("IsOfficialSigned(familyarchive) = false, want true")
	}
}

func TestCatalogConsumerMatchesLegacyFamilyArchiveAlias(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := signedCatalog(t, private, 1, "familyarchive")
	consumer := NewCatalogConsumer(filepath.Join(t.TempDir(), "catalog.json"), PluginTrustRoots{
		Registries: map[string]RegistryTrustRoot{"test": {PublicKey: public}},
	})
	consumer.client = catalogClient(t, raw, nil)

	got, err := consumer.Check(context.Background(), []ID{"archive"})
	if err != nil || len(got.Entries) != 1 || got.Entries[0].PluginID != "familyarchive" {
		t.Fatalf("Check([archive]) against legacy catalog = (%#v, %v), want 1 entry", got, err)
	}
}
