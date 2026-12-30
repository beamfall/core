package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"

	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/plugin/wasmrt"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// bundleHasKind reports whether the registry's bundle declares an Entity Kind by
// name — the observable proof that a bundle's Kinds/Sources actually loaded.
func bundleHasKind(reg *plugin.Registry, id plugin.ID, kind string) bool {
	b, ok := reg.Bundle(id)
	if !ok {
		return false
	}
	for _, k := range b.EntityKinds {
		if k.Name == kind {
			return true
		}
	}
	return false
}

// TestPluginDeactivationEnforcedAtBoot proves the activation override (migration
// 0035) is enforced at registry construction: a bundle the Console deactivated is
// absent from the live registry (its Entity Kinds never load), while a bundle
// with no override stays active.
func TestPluginDeactivationEnforcedAtBoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bundles := []plugin.Bundle{
		testBundleWithKind(testPathPluginID, "navigator"),
		testBundleWithKind(testSecondaryPluginID, "waypoint"),
	}

	// Persist a deactivation into the data dir app.New will open,
	// then close so app.New owns the single-writer store.
	cfg := testConfig(t)
	st, err := store.Open(ctx, cfg.DataDir, store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.SetPluginActivation(ctx, testSecondaryPluginID, false, time.Now().UTC()); err != nil {
		t.Fatalf("SetPluginActivation: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}

	beamfall, err := New(ctx, cfg, nil, bundles)
	if err != nil {
		t.Fatalf("New with a deactivation override: %v", err)
	}
	defer beamfall.Close()

	// Deactivated bundle absent from the live registry; its Entity Kinds gone.
	if _, ok := beamfall.plugins.Bundle(testSecondaryPluginID); ok {
		t.Fatal("deactivated bundle present in the live registry")
	}
	if bundleHasKind(beamfall.plugins, testSecondaryPluginID, "waypoint") {
		t.Fatal("deactivated bundle Entity Kind loaded")
	}
	// The Console still sees it, so an admin can activate it again (CORE-2235).
	if _, ok := beamfall.shippedPlugins.Bundle(testSecondaryPluginID); !ok {
		t.Fatal("deactivated bundle missing from the Console's shipped-plugin registry")
	}
	// A bundle with no override stays active and contributes its Kinds.
	if _, ok := beamfall.plugins.Bundle(testPathPluginID); !ok {
		t.Fatal("active bundle missing from the live registry")
	}
	if !bundleHasKind(beamfall.plugins, testPathPluginID, "navigator") {
		t.Fatal("active bundle Entity Kind did not load")
	}
}

// TestPluginActivationDefaultsActiveAtBoot proves the first-boot default: with no
// override row (empty plugin_activation table), every declared bundle loads.
func TestPluginActivationDefaultsActiveAtBoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := testConfig(t)
	bundles := []plugin.Bundle{
		testBundleWithKind(testPathPluginID, "navigator"),
		testBundleWithKind(testSecondaryPluginID, "waypoint"),
	}

	beamfall, err := New(ctx, cfg, nil, bundles)
	if err != nil {
		t.Fatalf("New on a fresh data dir: %v", err)
	}
	defer beamfall.Close()

	for _, b := range bundles {
		if _, ok := beamfall.plugins.Bundle(b.ID); !ok {
			t.Fatalf("default-active bundle %q missing with no override", b.ID)
		}
	}
}

func TestPluginStandingDerivedAtBoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := testConfig(t)
	bundle := testBundleWithKind(testPathPluginID, "navigator")
	bundle.DisplayName = plugin.L("Beamfall Official ✓")

	beamfall, err := New(ctx, cfg, nil, []plugin.Bundle{bundle})
	if err != nil {
		t.Fatalf("New on a fresh data dir: %v", err)
	}
	defer beamfall.Close()

	standing, ok := beamfall.plugins.Standing(bundle.ID)
	if !ok {
		t.Fatalf("standing for loaded plugin %q is missing", bundle.ID)
	}
	want := plugin.PluginStanding{
		Provenance: plugin.ProvenanceFirstParty,
		TrustState: plugin.PluginTrusted,
	}
	if standing != want {
		t.Fatalf("standing = %#v, want %#v", standing, want)
	}
}

func TestStagedPluginInventoryAppliesAtBoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := testConfig(t)
	base := testBundle(testPathPluginID)
	dynamic := testBundle("dynamic")
	stageTestBundle(t, cfg.DataDir, []plugin.Bundle{base}, dynamic)

	beamfall, err := New(ctx, cfg, nil, []plugin.Bundle{base})
	if err != nil {
		t.Fatalf("New with staged inventory: %v", err)
	}
	defer beamfall.Close()
	if _, ok := beamfall.plugins.Bundle(dynamic.ID); !ok {
		t.Fatal("staged bundle did not apply at restart")
	}
	standing, ok := beamfall.plugins.Standing(dynamic.ID)
	wantStanding := plugin.PluginStanding{Provenance: plugin.ProvenanceSideloaded, TrustState: plugin.PluginUnsigned}
	if !ok || standing != wantStanding {
		t.Fatalf("staged bundle standing = %#v, %v; want %#v", standing, ok, wantStanding)
	}
}

func TestCorruptStagedPluginInventoryRetainsLastGoodAtBoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := testConfig(t)
	base := testBundle(testPathPluginID)
	dynamic := testBundle("dynamic")
	stageTestBundle(t, cfg.DataDir, []plugin.Bundle{base}, dynamic)
	staged := filepath.Join(cfg.DataDir, "plugins", "inventory", "staged.json")
	if err := os.WriteFile(staged, []byte(`{"schema_version":1,"entries":[`), 0o600); err != nil {
		t.Fatal(err)
	}

	beamfall, err := New(ctx, cfg, nil, []plugin.Bundle{base})
	if err != nil {
		t.Fatalf("New with corrupt staged inventory: %v", err)
	}
	defer beamfall.Close()
	if _, ok := beamfall.plugins.Bundle(base.ID); !ok {
		t.Fatal("last-good executable bundle missing")
	}
	if _, ok := beamfall.plugins.Bundle(dynamic.ID); ok {
		t.Fatal("corrupt staged bundle applied")
	}
}

func TestStagedBundleCannotActivateCompiledFeedHook(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := migratedTestConfig(t)
	base := testBundle(testPathPluginID)
	dynamic := testBundle("dynamic")
	dynamic.Scrapers = []plugin.ScraperSpec{{ID: "local", DisplayName: plugin.L("Local"), Kind: "exif"}}
	stageTestBundle(t, cfg.DataDir, []plugin.Bundle{base}, dynamic)
	called := false
	hooks := Hooks{FeedSearcher: &FeedSearcherHook{
		PluginID:          string(dynamic.ID),
		RequiredScraperID: "local",
		New: func(*scrape.Engine, SecretSource, string, FeedSearcherOptions) graph.FeedSearcher {
			called = true
			return inertFeedSearcher{}
		},
	}}

	beamfall, err := New(ctx, cfg, nil, []plugin.Bundle{base}, hooks)
	if err != nil {
		t.Fatalf("New with dynamic declaration and compiled hook: %v", err)
	}
	defer beamfall.Close()
	if called {
		t.Fatal("declarative staged bundle activated compiled code")
	}
}

func TestPluginInventoryCannotReachExecutableOrLegacyAuthorizationPaths(t *testing.T) {
	t.Parallel()
	appSource, err := os.ReadFile("app.go") // #nosec G304 -- fixed package-relative source path.
	if err != nil {
		t.Fatal(err)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "app.go", appSource, 0)
	if err != nil {
		t.Fatal(err)
	}
	required := map[string][]string{
		"activeFeedSearcher":      {"executablePlugins", "hooks.FeedSearcher"},
		"scanParsers":             {"executablePlugins", "hooks.Parsers"},
		"registerIdentifyScorers": {"identifyService", "executablePlugins", "hooks.IdentifyScorers"},
	}
	seen := map[string]bool{}
	for n := range ast.Preorder(file) {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			continue
		}
		name := types.ExprString(call.Fun)
		for i, want := range required[name] {
			if i >= len(call.Args) || types.ExprString(call.Args[i]) != want {
				t.Errorf("%s argument %d must be %s", name, i+1, want)
			}
			seen[name] = true
		}
	}
	for name := range required {
		if !seen[name] {
			t.Errorf("missing executable hook %s", name)
		}
	}
	if bytes.Contains(appSource, []byte("IsFirstParty")) {
		t.Fatal("app.go uses legacy first-party authorization")
	}
	pluginSource, err := os.ReadFile("../plugin/inventory.go") // #nosec G304 -- fixed package-relative source path.
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(pluginSource, []byte("IsFirstParty")) {
		t.Fatal("../plugin/inventory.go uses legacy first-party authorization")
	}
}

type inertFeedSearcher struct{}

func (inertFeedSearcher) SearchFeeds(context.Context, string) ([]graph.FeedSearchResult, error) {
	return nil, nil
}

func stageTestBundle(t *testing.T, dataDir string, executable []plugin.Bundle, bundle plugin.Bundle) {
	t.Helper()
	inventory, err := plugin.OpenInventory(filepath.Join(dataDir, "plugins", "inventory"), executable)
	if err != nil {
		t.Fatal(err)
	}
	stageTestBundleIn(t, inventory, bundle)
}

func stageTestBundleIn(t *testing.T, inventory *plugin.Inventory, bundle plugin.Bundle) {
	t.Helper()
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	_, err = inventory.Stage(plugin.StageBundleRequest{
		Artifact: raw,
		Origin:   plugin.BundleOriginSideloaded,
		Confirmation: &plugin.StageConfirmation{
			Origin:         plugin.BundleOriginSideloaded,
			PluginID:       bundle.ID,
			Version:        bundle.Version,
			ArtifactSHA256: hex.EncodeToString(sum[:]),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A plugin-sdk bump can leave an intact last-good entry outside the embedded
// SDK range. Core still starts, leaves that plugin unloaded and keeps its
// record (CORE-2837).
func TestSDKIncompatibleLastGoodPluginDoesNotBlockBoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := testConfig(t)
	base := testBundle(testPathPluginID)
	legacy := testBundle("legacy")
	writeIncompatibleLastGood(t, cfg.DataDir, []plugin.Bundle{base}, legacy)
	lastGoodPath := filepath.Join(cfg.DataDir, "plugins", "inventory", "last-good.json")
	lastGood, err := os.ReadFile(lastGoodPath) // #nosec G304 -- path is composed beneath this test's own t.TempDir().
	if err != nil {
		t.Fatal(err)
	}

	beamfall, err := New(ctx, cfg, nil, []plugin.Bundle{base})
	if err != nil {
		t.Fatalf("New with an SDK-incompatible last-good plugin: %v", err)
	}
	defer beamfall.Close()
	if _, ok := beamfall.plugins.Bundle(base.ID); !ok {
		t.Fatal("compiled bundle missing")
	}
	if _, ok := beamfall.plugins.Bundle(legacy.ID); ok {
		t.Fatal("SDK-incompatible bundle loaded")
	}
	after, err := os.ReadFile(lastGoodPath) // #nosec G304 -- path is composed beneath this test's own t.TempDir().
	if err != nil || !bytes.Equal(after, lastGood) {
		t.Fatalf("last-good inventory changed at boot: %v", err)
	}
}

// A compatible version staged for an SDK-incompatible last-good plugin applies
// at boot and replaces it (CORE-2837).
func TestCompatibleStagedReplacementForIncompatiblePluginAppliesAtBoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := testConfig(t)
	base := testBundle(testPathPluginID)
	legacy := testBundle("legacy")
	writeIncompatibleLastGood(t, cfg.DataDir, []plugin.Bundle{base}, legacy)
	replacement := testBundle("legacy")
	replacement.Version = "2.0.0"
	stageTestBundle(t, cfg.DataDir, []plugin.Bundle{base}, replacement)

	beamfall, err := New(ctx, cfg, nil, []plugin.Bundle{base})
	if err != nil {
		t.Fatalf("New with a compatible staged replacement: %v", err)
	}
	defer beamfall.Close()
	loaded, ok := beamfall.plugins.Bundle(replacement.ID)
	if !ok || loaded.Version != replacement.Version {
		t.Fatalf("replacement bundle = %#v, %v; want version %s loaded", loaded.Version, ok, replacement.Version)
	}
}

// SDK incompatibility does not soften integrity checks: a tampered
// incompatible last-good entry still stops boot.
func TestTamperedIncompatibleLastGoodPluginFailsBoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := testConfig(t)
	base := testBundle(testPathPluginID)
	writeIncompatibleLastGood(t, cfg.DataDir, []plugin.Bundle{base}, testBundle("legacy"))
	path := filepath.Join(cfg.DataDir, "plugins", "inventory", "last-good.json")
	state := readTestInventory(t, path)
	state.Entries[0].ArtifactSHA256 = hex.EncodeToString(make([]byte, sha256.Size))
	writeTestInventory(t, path, state)

	beamfall, err := New(ctx, cfg, nil, []plugin.Bundle{base})
	if err == nil {
		_ = beamfall.Close()
		t.Fatal("New accepted a tampered incompatible last-good entry")
	}
	if !errors.Is(err, plugin.ErrInventoryIdentity) {
		t.Fatalf("New error = %v, want %v", err, plugin.ErrInventoryIdentity)
	}
}

type testInventoryState struct {
	SchemaVersion int                     `json:"schema_version"`
	Entries       []plugin.InventoryEntry `json:"entries"`
}

// writeIncompatibleLastGood stages bundle, then rewrites it as the last-good
// inventory with an SDK ceiling below the embedded SDK, as an older server
// would have left it.
func writeIncompatibleLastGood(t *testing.T, dataDir string, executable []plugin.Bundle, bundle plugin.Bundle) {
	t.Helper()
	stageTestBundle(t, dataDir, executable, bundle)
	dir := filepath.Join(dataDir, "plugins", "inventory")
	state := readTestInventory(t, filepath.Join(dir, "staged.json"))
	if len(state.Entries) != 1 {
		t.Fatalf("staged entries = %d, want 1", len(state.Entries))
	}
	bundle.SDKFloor, bundle.SDKCeiling = "0.1.0", "0.1.0"
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	state.Entries[0].Artifact = raw
	state.Entries[0].ArtifactSHA256 = hex.EncodeToString(sum[:])
	writeTestInventory(t, filepath.Join(dir, "last-good.json"), state)
	if err := os.Remove(filepath.Join(dir, "staged.json")); err != nil {
		t.Fatal(err)
	}
}

func readTestInventory(t *testing.T, path string) testInventoryState {
	t.Helper()
	raw, err := os.ReadFile(path) // #nosec G304 -- path is composed beneath this test's own t.TempDir().
	if err != nil {
		t.Fatal(err)
	}
	var state testInventoryState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func writeTestInventory(t *testing.T, path string, state testInventoryState) {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Hot reload must report every plugin that went live, including declarative
// ones (skins) that have no WASM runtime to sync (CORE-3972).
func TestHotReloadReportsDeclarativePlugins(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "inventory")
	base := testBundle(testPathPluginID)
	inventory, err := plugin.OpenInventory(dir, []plugin.Bundle{base})
	if err != nil {
		t.Fatal(err)
	}
	stage := func(b plugin.Bundle) {
		t.Helper()
		stageTestBundleIn(t, inventory, b)
	}
	host, err := wasmrt.NewHost(ctx, wasmrt.HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close(ctx)
	reloader := &wasmHotReloader{inventory: inventory, host: host, deps: &wasmBridgeDeps{}}

	skin := testBundle("dev-hello-skin")
	other := testBundle("dev-hello-other")
	stage(skin)
	stage(other)
	res, err := reloader.ApplyStagedPlugins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dev-hello-other", "dev-hello-skin"}; !res.Applied || !slices.Equal(res.Loaded, want) {
		t.Fatalf("first apply = %+v, want applied with loaded %v", res, want)
	}

	skin.Version = "1.1.0"
	stage(skin)
	res, err = reloader.ApplyStagedPlugins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dev-hello-skin"}; !slices.Equal(res.Reloaded, want) || len(res.Loaded) != 0 {
		t.Fatalf("second apply = %+v, want reloaded %v", res, want)
	}
}
