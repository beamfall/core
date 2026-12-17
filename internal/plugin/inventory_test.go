package plugin

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/catalogindex"
)

func TestInventoryStagesAndAppliesOnRestart(t *testing.T) {
	dir := t.TempDir()
	base := inventoryBundle("compiled")
	dynamic := inventoryBundle("dynamic")
	artifact := inventoryArtifact(t, dynamic)
	inventory, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	request := sideloadRequest(t, dynamic, artifact)

	if _, err := inventory.Stage(StageBundleRequest{
		Artifact: artifact,
		Origin:   BundleOriginSideloaded,
	}); !errors.Is(err, ErrInventoryConfirmation) {
		t.Fatalf("unconfirmed Stage error = %v", err)
	}
	entry, err := inventory.Stage(request)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Trust.State != PluginUnsigned {
		t.Fatalf("Trust = %q, want Unsigned", entry.Trust.State)
	}

	restarted, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	bundles, applied, err := restarted.Apply()
	if err != nil || !applied {
		t.Fatalf("Apply = %v, %v", applied, err)
	}
	if !hasInventoryBundle(bundles, base.ID) || !hasInventoryBundle(bundles, dynamic.ID) {
		t.Fatalf("applied bundles = %v", bundleIDs(bundles))
	}
	if _, err := os.Stat(filepath.Join(dir, "staged.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged file remains after apply: %v", err)
	}
}

func TestInventoryRejectsIncompatibleAndConflictingBundles(t *testing.T) {
	base := inventoryBundle("compiled")
	tests := []struct {
		name   string
		mutate func(*Bundle)
	}{
		{"newer floor", func(bundle *Bundle) { bundle.SDKFloor = "99.0.0" }},
		{"older ceiling", func(bundle *Bundle) { bundle.SDKCeiling = "0.1.0" }},
		{"compiled id collision", func(bundle *Bundle) { bundle.ID = base.ID }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			inventory, err := OpenInventory(dir, []Bundle{base})
			if err != nil {
				t.Fatal(err)
			}
			bundle := inventoryBundle("candidate")
			test.mutate(&bundle)
			artifact := inventoryArtifact(t, bundle)
			request := sideloadRequest(t, bundle, artifact)
			if _, err := inventory.Stage(request); err == nil {
				t.Fatal("Stage accepted invalid candidate")
			}
			if _, err := os.Stat(filepath.Join(dir, "staged.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid candidate wrote staged state: %v", err)
			}
		})
	}
}

// The entity-kind namespace is enforced against what the inventory ADDS. Two
// executable-owned bundles that already share a kind name are admitted as they
// always have been; a staged bundle that takes an executable kind is rejected.
func TestInventoryKindNamespaceScopedToStagedBundles(t *testing.T) {
	first := inventoryBundle("compiled-one")
	first.EntityKinds = []EntityKind{{Name: "maker", Archetype: "person"}}
	second := inventoryBundle("compiled-two")
	second.EntityKinds = []EntityKind{{Name: "maker", Archetype: "person"}}
	executable := []Bundle{first, second}

	if _, err := OpenInventory(t.TempDir(), executable); err != nil {
		t.Fatalf("executable set sharing a kind rejected: %v", err)
	}

	dir := t.TempDir()
	inventory, err := OpenInventory(dir, executable)
	if err != nil {
		t.Fatal(err)
	}
	candidate := inventoryBundle("candidate")
	candidate.EntityKinds = []EntityKind{{Name: "maker", Archetype: "person"}}
	artifact := inventoryArtifact(t, candidate)
	if _, err := inventory.Stage(sideloadRequest(t, candidate, artifact)); err == nil ||
		!strings.Contains(err.Error(), "global namespace") {
		t.Fatalf("Stage of kind-colliding candidate error = %v", err)
	}
}

func TestInventoryCorruptOrInterruptedCandidateRetainsLastGood(t *testing.T) {
	dir := t.TempDir()
	base := inventoryBundle("compiled")
	first := inventoryBundle("first")
	inventory, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	firstArtifact := inventoryArtifact(t, first)
	if _, err := inventory.Stage(sideloadRequest(t, first, firstArtifact)); err != nil {
		t.Fatal(err)
	}
	if _, applied, err := inventory.Apply(); err != nil || !applied {
		t.Fatalf("first Apply = %v, %v", applied, err)
	}
	lastGood, err := os.ReadFile(inventory.activePath())
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(inventory.stagedPath(), []byte(`{"schema_version":1,"entries":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	bundles, applied, err := inventory.Apply()
	if err == nil || applied || !hasInventoryBundle(bundles, first.ID) {
		t.Fatalf("corrupt Apply = bundles %v, applied %v, error %v", bundleIDs(bundles), applied, err)
	}
	after, err := os.ReadFile(inventory.activePath())
	if err != nil || !bytes.Equal(after, lastGood) {
		t.Fatalf("last-good changed after corrupt candidate: %v", err)
	}

	if err := os.Remove(inventory.stagedPath()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".plugin-state-interrupted.tmp"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	bundles, applied, err = restarted.Apply()
	if err != nil || applied || !hasInventoryBundle(bundles, first.ID) {
		t.Fatalf("interrupted Apply = bundles %v, applied %v, error %v", bundleIDs(bundles), applied, err)
	}
}

func TestInventoryBindsCatalogAndConfirmationToArtifact(t *testing.T) {
	dir := t.TempDir()
	bundle := inventoryBundle("catalogued")
	artifact := inventoryArtifact(t, bundle)
	digest := artifactDigest(artifact)
	catalog := &catalogindex.Entry{
		PluginID:       string(bundle.ID),
		Version:        bundle.Version,
		SDKFloor:       bundle.SDKFloor,
		SDKCeiling:     bundle.SDKCeiling,
		ArtifactSHA256: digest,
		DeliveryRef:    "delivery-catalogued",
	}
	inventory, err := OpenInventory(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := StageBundleRequest{
		Artifact: artifact,
		Catalog:  catalog,
		Origin:   BundleOriginRegistry,
	}
	if _, err := inventory.Stage(request); !errors.Is(err, ErrInventoryConfirmation) {
		t.Fatalf("unsigned registry Stage error = %v", err)
	}
	request.Confirmation = &StageConfirmation{
		Origin:         request.Origin,
		PluginID:       bundle.ID,
		Version:        bundle.Version,
		ArtifactSHA256: strings.Repeat("0", 64),
	}
	if _, err := inventory.Stage(request); !errors.Is(err, ErrInventoryConfirmation) {
		t.Fatalf("misbound confirmation error = %v", err)
	}
	request.Confirmation.ArtifactSHA256 = digest
	request.Catalog.ArtifactSHA256 = strings.Repeat("f", 64)
	if _, err := inventory.Stage(request); !errors.Is(err, ErrInventoryIdentity) {
		t.Fatalf("catalog mismatch error = %v", err)
	}
	request.Catalog.ArtifactSHA256 = digest
	if _, err := inventory.Stage(request); err != nil {
		t.Fatalf("bound Stage: %v", err)
	}
}

func TestInventoryPreservesVerifiedRegistryStanding(t *testing.T) {
	tests := []struct {
		name       string
		firstParty bool
		want       PluginProvenance
	}{
		{name: "first party", firstParty: true, want: ProvenanceFirstParty},
		{name: "third party", want: ProvenanceThirdParty},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			bundle := inventoryBundle("registry-" + strings.ReplaceAll(test.name, " ", "-"))
			inventory, err := OpenInventory(t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			entry, err := inventory.Stage(signedRegistryRequest(t, bundle, test.firstParty))
			if err != nil {
				t.Fatal(err)
			}
			wantStanding := PluginStanding{Provenance: test.want, TrustState: PluginTrusted}
			if got := (PluginStanding{Provenance: entry.Provenance, TrustState: entry.Trust.State}); got != wantStanding {
				t.Fatalf("staged standing = %#v, want %#v", got, wantStanding)
			}
			bundles, applied, err := inventory.Apply()
			if err != nil || !applied {
				t.Fatalf("Apply = %v, %v", applied, err)
			}
			standings, err := inventory.ActiveStandings()
			if err != nil {
				t.Fatal(err)
			}
			registry, err := NewInventoryRegistry(bundles, nil, standings)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := registry.Standing(bundle.ID)
			if !ok || got != wantStanding {
				t.Fatalf("active standing = %#v, %v; want %#v", got, ok, wantStanding)
			}
		})
	}
}

func signedRegistryRequest(t *testing.T, bundle Bundle, firstParty bool) StageBundleRequest {
	t.Helper()
	artifact := inventoryArtifact(t, bundle)
	digest := artifactDigest(artifact)
	authorPublic, authorPrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	registryPublic, registryPrivate, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest := artifactManifest{
		PluginID:       string(bundle.ID),
		Version:        bundle.Version,
		ArtifactSHA256: digest,
		AuthorKeyID:    "author-test",
		IssuedAt:       time.Date(2026, 8, 14, 0, 0, 0, 0, time.UTC),
	}
	canonical, err := canonicalManifest(manifest)
	if err != nil {
		t.Fatal(err)
	}
	authorSignature := base64.RawURLEncoding.EncodeToString(ed25519.Sign(authorPrivate, canonical))
	countersigned, err := canonicalArtifactSigned(canonical, authorSignature)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(countersignedArtifact{
		AuthorSigned: authorSignedArtifact{
			Manifest:        manifest,
			AuthorSignature: authorSignature,
		},
		ChecksVersion:            "checks-test",
		RegistryKeyID:            "registry-test",
		RegistryCountersignature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(registryPrivate, countersigned)),
	})
	if err != nil {
		t.Fatal(err)
	}
	firstPartyAuthors := map[string]struct{}{}
	if firstParty {
		firstPartyAuthors[manifest.AuthorKeyID] = struct{}{}
	}
	return StageBundleRequest{
		Artifact: artifact,
		Envelope: envelope,
		Roots: PluginTrustRoots{
			Authors:                map[string]ed25519.PublicKey{manifest.AuthorKeyID: authorPublic},
			Registries:             map[string]RegistryTrustRoot{"registry-test": {PublicKey: registryPublic, ChecksVersions: map[string]struct{}{"checks-test": {}}}},
			ChecksVersions:         map[string]struct{}{"checks-test": {}},
			FirstPartyAuthorKeyIDs: firstPartyAuthors,
		},
		Catalog: &catalogindex.Entry{
			PluginID:       string(bundle.ID),
			Version:        bundle.Version,
			SDKFloor:       bundle.SDKFloor,
			SDKCeiling:     bundle.SDKCeiling,
			ArtifactSHA256: digest,
			DeliveryRef:    "delivery-" + string(bundle.ID),
		},
		Origin: BundleOriginRegistry,
	}
}

func inventoryBundle(id string) Bundle {
	return Bundle{
		ID:           ID(id),
		Version:      "1.0.0",
		SDKFloor:     "0.1.0",
		SDKCeiling:   sdk.Version,
		DisplayName:  L("Inventory Fixture"),
		MediaLabel:   L("Entry"),
		MediaClasses: []string{"video"},
		Layouts:      []LayoutSpec{{ID: "home", Role: "browse"}},
	}
}

func inventoryArtifact(t *testing.T, bundle Bundle) []byte {
	t.Helper()
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sideloadRequest(t *testing.T, bundle Bundle, artifact []byte) StageBundleRequest {
	t.Helper()
	digest := artifactDigest(artifact)
	return StageBundleRequest{
		Artifact: artifact,
		Origin:   BundleOriginSideloaded,
		Confirmation: &StageConfirmation{
			Origin:         BundleOriginSideloaded,
			PluginID:       bundle.ID,
			Version:        bundle.Version,
			ArtifactSHA256: digest,
		},
	}
}

func artifactDigest(artifact []byte) string {
	sum := sha256.Sum256(artifact)
	return hex.EncodeToString(sum[:])
}

func hasInventoryBundle(bundles []Bundle, id ID) bool {
	for _, bundle := range bundles {
		if bundle.ID == id {
			return true
		}
	}
	return false
}

func bundleIDs(bundles []Bundle) []ID {
	ids := make([]ID, 0, len(bundles))
	for _, bundle := range bundles {
		ids = append(ids, bundle.ID)
	}
	return ids
}

// A plugin-sdk bump can leave an intact last-good entry outside the embedded
// SDK range (CORE-2837). Startup keeps the entry on disk, does not load it, and
// lists it as incompatible; staging another plugin carries it forward.
func TestInventoryKeepsSDKIncompatibleLastGoodInactive(t *testing.T) {
	dir := t.TempDir()
	base := inventoryBundle("compiled")
	legacy := inventoryBundle("legacy")
	legacy.SDKCeiling = "0.1.0"
	other := inventoryBundle("other")
	writeLastGoodInventory(t, dir, sideloadedInventoryEntry(t, legacy), sideloadedInventoryEntry(t, other))
	lastGood, err := os.ReadFile(filepath.Join(dir, "last-good.json")) // #nosec G304 -- path is composed beneath this test's own t.TempDir().
	if err != nil {
		t.Fatal(err)
	}

	inventory, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatalf("OpenInventory with an SDK-incompatible last-good entry: %v", err)
	}
	bundles, applied, err := inventory.Apply()
	if err != nil || applied {
		t.Fatalf("Apply = applied %v, error %v", applied, err)
	}
	if !hasInventoryBundle(bundles, base.ID) || !hasInventoryBundle(bundles, other.ID) || hasInventoryBundle(bundles, legacy.ID) {
		t.Fatalf("loaded bundles = %v, want compiled and other without legacy", bundleIDs(bundles))
	}
	incompatible, err := inventory.Incompatible()
	if err != nil || len(incompatible) != 1 || incompatible[0].Bundle.ID != legacy.ID {
		t.Fatalf("Incompatible = %#v, %v; want legacy", incompatible, err)
	}
	wantStanding := PluginStanding{Provenance: ProvenanceSideloaded, TrustState: PluginUnsigned}
	if incompatible[0].Standing != wantStanding {
		t.Fatalf("incompatible standing = %#v, want %#v", incompatible[0].Standing, wantStanding)
	}
	if reason := incompatible[0].Reason(); !strings.Contains(reason, "[0.1.0, 0.1.0]") || !strings.Contains(reason, sdk.Version) {
		t.Fatalf("Reason = %q, want the range and the embedded SDK", reason)
	}
	if _, err := inventory.ActiveStandings(); err != nil {
		t.Fatalf("ActiveStandings: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "last-good.json")) // #nosec G304 -- path is composed beneath this test's own t.TempDir().
	if err != nil || !bytes.Equal(after, lastGood) {
		t.Fatalf("last-good changed at startup: %v", err)
	}

	third := inventoryBundle("third")
	if _, err := inventory.Stage(sideloadRequest(t, third, inventoryArtifact(t, third))); err != nil {
		t.Fatalf("Stage beside an incompatible entry: %v", err)
	}
	restarted, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	bundles, applied, err = restarted.Apply()
	if err != nil || !applied || !hasInventoryBundle(bundles, third.ID) || hasInventoryBundle(bundles, legacy.ID) {
		t.Fatalf("Apply = bundles %v, applied %v, error %v", bundleIDs(bundles), applied, err)
	}
	if incompatible, err := restarted.Incompatible(); err != nil || len(incompatible) != 1 || incompatible[0].Bundle.ID != legacy.ID {
		t.Fatalf("Incompatible after staging another plugin = %#v, %v; want legacy kept", incompatible, err)
	}
}

// A compatible version staged for an incompatible last-good plugin replaces it
// by plugin ID and loads at the next Apply (CORE-2837).
func TestInventoryAppliesCompatibleReplacementForIncompatibleLastGood(t *testing.T) {
	dir := t.TempDir()
	base := inventoryBundle("compiled")
	legacy := inventoryBundle("legacy")
	legacy.SDKCeiling = "0.1.0"
	writeLastGoodInventory(t, dir, sideloadedInventoryEntry(t, legacy))

	inventory, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	replacement := inventoryBundle("legacy")
	replacement.Version = "2.0.0"
	if _, err := inventory.Stage(sideloadRequest(t, replacement, inventoryArtifact(t, replacement))); err != nil {
		t.Fatalf("Stage compatible replacement: %v", err)
	}
	staged, _, err := readInventoryState(inventory.stagedPath())
	if err != nil || len(staged.Entries) != 1 {
		t.Fatalf("staged entries = %d, %v; want the replacement only", len(staged.Entries), err)
	}

	restarted, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	bundles, applied, err := restarted.Apply()
	if err != nil || !applied {
		t.Fatalf("Apply = applied %v, error %v", applied, err)
	}
	var loaded Bundle
	for _, bundle := range bundles {
		if bundle.ID == replacement.ID {
			loaded = bundle
		}
	}
	if loaded.Version != replacement.Version {
		t.Fatalf("loaded bundles = %v, legacy version %q; want replacement %q", bundleIDs(bundles), loaded.Version, replacement.Version)
	}
	if incompatible, err := restarted.Incompatible(); err != nil || len(incompatible) != 0 {
		t.Fatalf("Incompatible after replacement = %#v, %v; want none", incompatible, err)
	}
}

// SDK incompatibility never excuses an integrity failure: a tampered or
// colliding incompatible entry still fails closed.
func TestInventoryIncompatibleEntryStillFailsClosedOnIntegrity(t *testing.T) {
	base := inventoryBundle("compiled")
	legacy := inventoryBundle("legacy")
	legacy.SDKCeiling = "0.1.0"
	tests := []struct {
		name    string
		wantErr error
		entries func(t *testing.T) []InventoryEntry
	}{
		{"digest mismatch", ErrInventoryIdentity, func(t *testing.T) []InventoryEntry {
			entry := sideloadedInventoryEntry(t, legacy)
			entry.ArtifactSHA256 = strings.Repeat("0", 64)
			return []InventoryEntry{entry}
		}},
		{"unknown origin", nil, func(t *testing.T) []InventoryEntry {
			entry := sideloadedInventoryEntry(t, legacy)
			entry.Origin = "elsewhere"
			return []InventoryEntry{entry}
		}},
		{"duplicate plugin id", nil, func(t *testing.T) []InventoryEntry {
			replacement := legacy
			replacement.SDKCeiling = sdk.Version
			return []InventoryEntry{sideloadedInventoryEntry(t, legacy), sideloadedInventoryEntry(t, replacement)}
		}},
		{"compiled id collision", nil, func(t *testing.T) []InventoryEntry {
			colliding := legacy
			colliding.ID = base.ID
			return []InventoryEntry{sideloadedInventoryEntry(t, colliding)}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			writeLastGoodInventory(t, dir, test.entries(t)...)
			_, err := OpenInventory(dir, []Bundle{base})
			if err == nil {
				t.Fatal("OpenInventory accepted an invalid incompatible entry")
			}
			if test.wantErr != nil && !errors.Is(err, test.wantErr) {
				t.Fatalf("OpenInventory error = %v, want %v", err, test.wantErr)
			}
		})
	}
}

func sideloadedInventoryEntry(t *testing.T, bundle Bundle) InventoryEntry {
	t.Helper()
	artifact := inventoryArtifact(t, bundle)
	return InventoryEntry{
		Artifact:       artifact,
		ArtifactSHA256: artifactDigest(artifact),
		Trust:          trustAssessment(PluginUnsigned),
		Provenance:     ProvenanceSideloaded,
		Origin:         BundleOriginSideloaded,
	}
}

func writeLastGoodInventory(t *testing.T, dir string, entries ...InventoryEntry) {
	t.Helper()
	state := inventoryState{SchemaVersion: inventorySchemaVersion, Entries: entries}
	if err := saveInventoryState(filepath.Join(dir, "last-good.json"), state); err != nil {
		t.Fatal(err)
	}
}

func TestInventoryStageRemoveAndRollbackHistory(t *testing.T) {
	dir := t.TempDir()
	base := inventoryBundle("compiled")
	inv, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	if inv.Dir() != dir {
		t.Fatalf("Dir() = %q, want %q", inv.Dir(), dir)
	}
	if count, err := inv.HistoryCount(); err != nil || count != 0 {
		t.Fatalf("initial HistoryCount = %d, %v", count, err)
	}
	if _, err := inv.StageRollback(); !errors.Is(err, ErrInventoryNoHistory) {
		t.Fatalf("empty StageRollback = %v, want ErrInventoryNoHistory", err)
	}
	if err := inv.StageRemove(base.ID); !errors.Is(err, ErrInventoryNotFound) {
		t.Fatalf("StageRemove compiled = %v, want ErrInventoryNotFound", err)
	}

	// Stage and apply 6 updates of dynamic bundle to test maxInventoryHistory = 5 cap.
	for i := 1; i <= 6; i++ {
		dyn := inventoryBundle("dynamic")
		dyn.Version = fmt.Sprintf("1.0.%d", i)
		art := inventoryArtifact(t, dyn)
		if _, err := inv.Stage(sideloadRequest(t, dyn, art)); err != nil {
			t.Fatalf("Stage %d: %v", i, err)
		}
		if staged, found, err := inv.StagedEntries(); err != nil || !found || len(staged) != 1 {
			t.Fatalf("StagedEntries %d = (%d, %v, %v)", i, len(staged), found, err)
		}
		restarted, err := OpenInventory(dir, []Bundle{base})
		if err != nil {
			t.Fatal(err)
		}
		bundles, applied, err := restarted.Apply()
		if err != nil || !applied || !hasInventoryBundle(bundles, dyn.ID) {
			t.Fatalf("Apply %d = (%v, %v, %v)", i, bundleIDs(bundles), applied, err)
		}
		inv = restarted
	}
	if count, err := inv.HistoryCount(); err != nil || count != maxInventoryHistory {
		t.Fatalf("HistoryCount after 6 applies = %d, %v (want %d)", count, err, maxInventoryHistory)
	}
	if active := inv.ActiveEntries(); len(active) != 1 {
		t.Fatalf("ActiveEntries = %d, want 1", len(active))
	}

	// StageRemove removes dynamic plugin on next Apply and keeps last-good/staged at schema_version 1.
	if err := inv.StageRemove("dynamic"); err != nil {
		t.Fatalf("StageRemove(dynamic): %v", err)
	}
	rawStaged, err := os.ReadFile(filepath.Join(dir, "staged.json")) // #nosec G304 -- temp dir
	if err != nil {
		t.Fatal(err)
	}
	var rawCheck map[string]any
	if err := json.Unmarshal(rawStaged, &rawCheck); err != nil || rawCheck["schema_version"] != float64(1) {
		t.Fatalf("staged schema_version = %v, want 1", rawCheck["schema_version"])
	}

	restarted, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	bundles, applied, err := restarted.Apply()
	if err != nil || !applied || hasInventoryBundle(bundles, "dynamic") {
		t.Fatalf("Apply after StageRemove = (%v, %v, %v)", bundleIDs(bundles), applied, err)
	}

	// StageRollback restores dynamic 1.0.6 on Apply.
	entriesCount, err := restarted.StageRollback()
	if err != nil || entriesCount != 1 {
		t.Fatalf("StageRollback = (%d, %v), want (1, nil)", entriesCount, err)
	}
	rolled, err := OpenInventory(dir, []Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	bundles, applied, err = rolled.Apply()
	if err != nil || !applied || !hasInventoryBundle(bundles, "dynamic") {
		t.Fatalf("Apply after StageRollback = (%v, %v, %v)", bundleIDs(bundles), applied, err)
	}
}

func TestInventoryZeroCompiledBundlesLoadsDynamicBFP(t *testing.T) {
	dir := t.TempDir()
	addon := inventoryBundle("dynamic-bfp")
	bfpBytes, err := BuildBFP(addon, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := OpenInventory(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inv.Stage(sideloadRequest(t, addon, bfpBytes)); err != nil {
		t.Fatal(err)
	}
	restarted, err := OpenInventory(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	bundles, applied, err := restarted.Apply()
	if err != nil || !applied {
		t.Fatalf("Apply() with zero builtins = (%v, %v, %v)", bundleIDs(bundles), applied, err)
	}
	standings, err := restarted.ActiveStandings()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := NewInventoryRegistry(bundles, nil, standings)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Bundle("dynamic-bfp"); !ok {
		t.Fatal("expected dynamic-bfp bundle in zero-builtin registry")
	}
	builtins, err := NewBuiltinRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(builtins.IDs()) != 0 {
		t.Fatalf("expected 0 builtin IDs, got %v", builtins.IDs())
	}
}

func TestInventoryRequireStageConfirmationNonTrustedStates(t *testing.T) {
	bundle := inventoryBundle("unrecognized-stage")
	inv, err := OpenInventory(filepath.Join(t.TempDir(), "inv"), nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. PluginUnrecognized (unknown author root) must reject without explicit confirmation.
	unrecognizedReq := signedRegistryRequest(t, bundle, false)
	delete(unrecognizedReq.Roots.Authors, "author-test")
	if _, err := inv.Stage(unrecognizedReq); !errors.Is(err, ErrInventoryConfirmation) {
		t.Fatalf("unconfirmed PluginUnrecognized Stage = %v, want ErrInventoryConfirmation", err)
	}

	// 2. PluginRevoked must reject when unconfirmed in requireStageConfirmation.
	revokedReq := signedRegistryRequest(t, bundle, false)
	revokedReq.RevokedAuthorKeyIDs = []string{"author-test"}
	if _, err := inv.Stage(revokedReq); !errors.Is(err, ErrInventoryConfirmation) {
		t.Fatalf("unconfirmed PluginRevoked Stage = %v, want ErrInventoryConfirmation", err)
	}

	// 3. PluginTampered must reject when unconfirmed in requireStageConfirmation.
	tamperedReq := signedRegistryRequest(t, bundle, false)
	tamperedReq.Envelope = []byte(`{"bad":true}`)
	if _, err := inv.Stage(tamperedReq); !errors.Is(err, ErrInventoryConfirmation) {
		t.Fatalf("unconfirmed PluginTampered Stage = %v, want ErrInventoryConfirmation", err)
	}

	// 4. Trusted registry bundle succeeds without confirmation; confirmed Unrecognized succeeds as Sideloaded.
	trustedReq := signedRegistryRequest(t, bundle, false)
	if _, err := inv.Stage(trustedReq); err != nil {
		t.Fatalf("trusted Stage: %v", err)
	}

	unrecognizedReq.Confirmation = &StageConfirmation{
		Origin:         BundleOriginRegistry,
		PluginID:       bundle.ID,
		Version:        bundle.Version,
		ArtifactSHA256: artifactDigest(unrecognizedReq.Artifact),
	}
	staged, err := inv.Stage(unrecognizedReq)
	if err != nil {
		t.Fatalf("confirmed PluginUnrecognized Stage: %v", err)
	}
	if staged.Trust.State != PluginUnrecognized || staged.Provenance != ProvenanceSideloaded {
		t.Fatalf("staged standing = (%q, %q), want (Unrecognized, Sideloaded)", staged.Trust.State, staged.Provenance)
	}
}

func TestOfficialKindSharing(t *testing.T) {
	first, second := inventoryBundle("first"), inventoryBundle("second")
	first.EntityKinds = []EntityKind{{Name: "maker", Archetype: "person"}}
	second.EntityKinds = []EntityKind{{Name: "maker", Archetype: "person"}}
	dir := t.TempDir()
	inv, err := OpenInventory(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"1.0.0", "1.1.0"} {
		for _, b := range []Bundle{first, second} {
			b.Version = version
			if _, err := inv.Stage(signedRegistryRequest(t, b, true)); err != nil {
				t.Fatal(err)
			}
		}
		if bundles, applied, err := inv.Apply(); err != nil || !applied || len(bundles) != 2 {
			t.Fatalf("apply %s: %d bundles, applied=%v, err=%v", version, len(bundles), applied, err)
		}
		inv, err = OpenInventory(dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range inv.active.Entries {
			if e.Catalog.Version != version {
				t.Fatalf("unexpected revision %v", e.Catalog.Version)
			}
		}
	}
	for _, tc := range []string{"different archetype", "third party", "sideload", "executable"} {
		t.Run(tc, func(t *testing.T) {
			candidate := inventoryBundle("other")
			candidate.EntityKinds = []EntityKind{{Name: "maker", Archetype: "person"}}
			if tc == "different archetype" {
				candidate.EntityKinds[0].Archetype = "category"
			}
			if tc == "executable" {
				if _, err := OpenInventory(dir, []Bundle{candidate}); err == nil || !strings.Contains(err.Error(), "global namespace") {
					t.Fatalf("collision: %v", err)
				}
				return
			}
			req := signedRegistryRequest(t, candidate, tc != "third party")
			if tc == "sideload" {
				req = sideloadRequest(t, candidate, inventoryArtifact(t, candidate))
			}
			if _, err := inv.Stage(req); err == nil || !strings.Contains(err.Error(), "global namespace") {
				t.Fatalf("collision: %v", err)
			}
			if _, ok, err := inv.StagedEntries(); ok || err != nil {
				t.Fatalf("unexpected staged state: %v %v", ok, err)
			}
			other, err := OpenInventory(t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := other.Stage(req); err != nil {
				t.Fatal(err)
			}
			if _, err := other.Stage(signedRegistryRequest(t, first, true)); err == nil || !strings.Contains(err.Error(), "global namespace") {
				t.Fatalf("reverse collision: %v", err)
			}
		})
	}
}

func TestOfficialStandaloneCannotHideMissingExtensionSlot(t *testing.T) {
	inv, err := OpenInventory(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	parent := inventoryBundle("parent")
	child := inventoryBundle("child")
	child.Extends = &sdk.ExtensionBindingSpec{ParentPluginID: parent.ID, ExtensionPointID: "missing", Interface: "example.v1", InterfaceVersion: "1.0.0"}
	if _, err := inv.Stage(signedRegistryRequest(t, child, true)); err != nil {
		t.Fatal(err)
	}
	if _, err := inv.Stage(signedRegistryRequest(t, parent, true)); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("unknown parent slot: %v", err)
	}
}

func TestOfficialKindSharingSurvivesSDKChange(t *testing.T) {
	dir := t.TempDir()
	var entries []InventoryEntry
	for _, id := range []string{"older", "current"} {
		b := inventoryBundle(id)
		b.EntityKinds = []EntityKind{{Name: "maker", Archetype: "person"}}
		if id == "older" {
			b.SDKCeiling = "0.1.0"
		}
		req := signedRegistryRequest(t, b, true)
		trust := AssessPluginTrust(req.Artifact, req.Envelope, req.Roots, nil)
		if trust.State != PluginTrusted || inventoryProvenance(req, trust) != ProvenanceFirstParty {
			t.Fatal("expected trusted registry fixture")
		}
		entries = append(entries, InventoryEntry{Artifact: req.Artifact, ArtifactSHA256: artifactDigest(req.Artifact), Origin: req.Origin, Envelope: req.Envelope, Catalog: req.Catalog, Trust: trust, Provenance: ProvenanceFirstParty})
	}
	writeLastGoodInventory(t, dir, entries...)
	inv, err := OpenInventory(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := inv.Apply()
	if err != nil || len(got) != 1 || got[0].ID != "current" {
		t.Fatalf("restart: %v, %v", bundleIDs(got), err)
	}
	next := inventoryBundle("older")
	next.Version = "1.1.0"
	next.EntityKinds = got[0].EntityKinds
	if _, err := inv.Stage(signedRegistryRequest(t, next, true)); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := inv.Apply(); err != nil || !ok || len(got) != 2 {
		t.Fatalf("replacement: %v, %v", bundleIDs(got), err)
	}
}

func TestOfficialSharedFieldsRejectConflictingUpdate(t *testing.T) {
	dir := t.TempDir()
	inv, err := OpenInventory(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"alpha", "middle", "zulu"} {
		b := inventoryBundle(id)
		k := EntityKind{Name: "maker", Archetype: "person"}
		if id == "middle" {
			k.OrphanPolicy = "retain"
		}
		if id != "middle" {
			k.Fields = []FieldSpec{{Name: "rank", Type: "text", Filterable: true}}
		}
		b.EntityKinds = []EntityKind{k}
		if _, err := inv.Stage(signedRegistryRequest(t, b, true)); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := inv.Apply(); err != nil || !ok {
		t.Fatalf("baseline: %v", err)
	}
	for _, id := range []string{"alpha", "zulu", "new-owner"} {
		b := inventoryBundle(id)
		b.Version = "2.0.0"
		b.EntityKinds = []EntityKind{{Name: "maker", Archetype: "person", Fields: []FieldSpec{{Name: "rank", Type: "number", Filterable: true}}}}
		if _, err := inv.Stage(signedRegistryRequest(t, b, true)); err == nil || !strings.Contains(err.Error(), "maker.rank") {
			t.Fatalf("stage %s: %v", id, err)
		}
	}
	if _, staged, err := inv.StagedEntries(); err != nil || staged {
		t.Fatalf("unexpected candidate: %v %v", staged, err)
	}
	restarted, err := OpenInventory(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	bundles, applied, err := restarted.Apply()
	if err != nil || applied || len(bundles) != 3 {
		t.Fatalf("restart: %d %v %v", len(bundles), applied, err)
	}
	for _, b := range bundles {
		if b.Version != "1.0.0" {
			t.Fatalf("unexpected replacement: %s %s", b.ID, b.Version)
		}
	}
}
