package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/plugin/wasmrt"
	"github.com/beamfall/core/internal/pluginsurface"
	scanpkg "github.com/beamfall/core/internal/scan"
	schedulepkg "github.com/beamfall/core/internal/schedule"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/subtitlesearch"
	"github.com/beamfall/core/internal/webhook"
	sdk "github.com/beamfall/plugin-sdk"
)

const wasmTestPluginID = "wasm-fixture"

// wasmCatalogFixture seeds a bound Profile that sees one Library, a second
// Library outside that Profile, and a restricted Library nobody has revealed.
type wasmCatalogFixture struct {
	st         *store.Store
	profile    store.Profile
	lib        store.Library
	otherLib   store.Library
	restricted store.Library
	media      store.Media
	media2     store.Media
	otherMedia store.Media
	hidden     store.Media
}

func newWASMCatalogFixture(t *testing.T) *wasmCatalogFixture {
	t.Helper()
	st := storetest.Open(t)
	ctx := t.Context()
	f := &wasmCatalogFixture{st: st}
	var err error
	f.lib, err = st.CreateLibrary(ctx, "Bound Lib", false, "fixture.plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	f.otherLib, err = st.CreateLibrary(ctx, "Other Lib", false, "fixture.plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	f.restricted, err = st.CreateLibrary(ctx, "Restricted Lib", true, "fixture.plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	f.media = wasmImportMedia(t, st, f.lib.ID, "Zephyr Voyage", "zephyr.mkv")
	f.media2 = wasmImportMedia(t, st, f.lib.ID, "Quasar Drift", "quasar.mkv")
	f.otherMedia = wasmImportMedia(t, st, f.otherLib.ID, "Zephyr Elsewhere", "elsewhere.mkv")
	f.hidden = wasmImportMedia(t, st, f.restricted.ID, "Zephyr Hidden", "hidden.mkv")

	f.profile, err = st.CreateProfile(ctx, "Bound Viewer", store.ProfileAdult, store.LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	f.profile, err = st.SetProfileLibraries(ctx, f.profile.ID, []store.LibraryID{f.lib.ID})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func wasmImportMedia(t *testing.T, st *store.Store, libraryID store.LibraryID, title, name string) store.Media {
	t.Helper()
	ctx := t.Context()
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, libraryID, []string{root}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, []byte("video:"+title), 0o600); err != nil {
		t.Fatal(err)
	}
	fp, err := store.HashMediaFileContent(path)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          libraryID,
		Path:               path,
		Title:              title,
		Year:               2024,
		Container:          "mkv",
		Codec:              "h264",
		Class:              store.MediaClassVideo,
		ContentFingerprint: fp,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (f *wasmCatalogFixture) grant(t *testing.T, kind string, approved bool, profile store.ProfileID, all bool) {
	t.Helper()
	if err := f.st.SetPluginGrant(t.Context(), store.PluginGrantRow{
		PluginID: wasmTestPluginID, Kind: kind, Approved: approved, BoundProfileID: profile, AllLibraries: all,
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func (f *wasmCatalogFixture) hasActivity(t *testing.T, action string) bool {
	t.Helper()
	entries, err := f.st.ActivityEntries(t.Context(), store.ActivityQuery{
		Filter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		Limit:  500,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Action == action && e.TargetType == "plugin" && e.TargetID == wasmTestPluginID {
			return true
		}
	}
	return false
}

func newEmptyWASMHost(t *testing.T) *wasmrt.Host {
	t.Helper()
	host, err := wasmrt.NewHost(t.Context(), wasmrt.HostOptions{})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	t.Cleanup(func() { _ = host.Close(context.Background()) })
	return host
}

func TestWASMBridgeDepsAccessorsAndBundles(t *testing.T) {
	t.Parallel()
	var nilDeps *wasmBridgeDeps
	nilDeps.setHost(nil)
	nilDeps.setLifecycle(nil)
	nilDeps.setArtwork(nil)
	nilDeps.setExtensionBroker(nil)
	nilDeps.syncBundles([]plugin.ActiveWASMModule{{Bundle: plugin.Bundle{ID: "x"}}})
	if nilDeps.getHost() != nil || nilDeps.getLifecycle() != nil || nilDeps.getOutbound() != nil ||
		nilDeps.getArtwork() != nil || nilDeps.getExtensionBroker() != nil {
		t.Fatal("nil deps returned a non-nil seam")
	}
	if _, ok := nilDeps.bundleFor("x"); ok {
		t.Fatal("nil deps resolved a bundle")
	}

	deps := newWASMBridgeDeps(nil)
	if _, ok := deps.bundleFor("missing"); ok {
		t.Fatal("empty deps resolved a bundle")
	}
	// Nil seams never overwrite.
	deps.setLifecycle(nil)
	deps.setArtwork(nil)
	deps.setExtensionBroker(nil)
	if deps.getLifecycle() != nil || deps.getOutbound() != nil || deps.getArtwork() != nil || deps.getExtensionBroker() != nil {
		t.Fatal("nil setter populated a seam")
	}

	st := storetest.Open(t)
	lc := integrationLifecycle(st)
	deps.setLifecycle(lc)
	if deps.getLifecycle() != lc || deps.getOutbound() == nil {
		t.Fatal("setLifecycle did not wire lifecycle and hardened outbound proxy")
	}
	w := &recordingArtworkWriter{}
	deps.setArtwork(w)
	if deps.getArtwork() != w {
		t.Fatal("artwork writer not stored")
	}
	b := &fakeExtensionBroker{}
	deps.setExtensionBroker(b)
	if deps.getExtensionBroker() != b {
		t.Fatal("extension broker not stored")
	}
	host := newEmptyWASMHost(t)
	deps.setHost(host)
	if deps.getHost() != host {
		t.Fatal("host not stored")
	}

	zero := &wasmBridgeDeps{}
	zero.syncBundles([]plugin.ActiveWASMModule{
		{Bundle: plugin.Bundle{ID: "alpha", Version: "1.0.0"}},
		{Bundle: plugin.Bundle{ID: "beta", Version: "2.0.0"}},
	})
	zero.syncBundles([]plugin.ActiveWASMModule{{Bundle: plugin.Bundle{ID: "alpha", Version: "1.1.0"}}})
	got, ok := zero.bundleFor("alpha")
	if !ok || got.Version != "1.1.0" {
		t.Fatalf("bundleFor(alpha) = %+v, %v; want resynced 1.1.0", got, ok)
	}
	if got, ok := zero.bundleFor("beta"); !ok || got.Version != "2.0.0" {
		t.Fatalf("bundleFor(beta) = %+v, %v", got, ok)
	}
}

func TestWASMOutboundAdapterEnforcesApprovedOrigins(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	const origin = "https://approved.example.test"

	unwired := wasmOutboundAdapter{deps: newWASMBridgeDeps(nil), st: st}
	if err := unwired.CheckOutbound(ctx, wasmTestPluginID, origin+"/x"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("CheckOutbound without lifecycle = %v, want permission denied", err)
	}
	if _, err := unwired.RequestOutbound(ctx, wasmTestPluginID, wasmrt.WASMOutboundRequest{Method: "GET", URL: origin}); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("RequestOutbound without proxy = %v, want permission denied", err)
	}

	deps := newWASMBridgeDeps(nil)
	lc := integrationLifecycle(st)
	deps.setLifecycle(lc)
	a := wasmOutboundAdapter{deps: deps, st: st}

	for _, bad := range []string{"not a url", "/relative/only", "://missing"} {
		if err := a.CheckOutbound(ctx, wasmTestPluginID, bad); err == nil || errors.Is(err, integrationhost.ErrPermissionDenied) {
			t.Fatalf("CheckOutbound(%q) = %v, want invalid URL error", bad, err)
		}
	}
	if err := a.CheckOutbound(ctx, wasmTestPluginID, origin+"/v1"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("CheckOutbound without policy = %v, want permission denied", err)
	}
	if err := lc.RegisterOutboundDeclaration(ctx, plugin.OutboundDeclaration{
		PluginID: wasmTestPluginID,
		Origins:  []string{origin, "https://declared-only.example.test"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := lc.ApproveOutboundOrigin(ctx, wasmTestPluginID, origin); err != nil {
		t.Fatal(err)
	}
	if err := a.CheckOutbound(ctx, wasmTestPluginID, "  "+origin+"/v1/items?q=1 "); err != nil {
		t.Fatalf("CheckOutbound(approved) = %v", err)
	}
	if err := a.CheckOutbound(ctx, wasmTestPluginID, "https://declared-only.example.test/v1"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("CheckOutbound(declared, unapproved) = %v, want permission denied", err)
	}
	if err := a.CheckOutbound(ctx, wasmTestPluginID, "http://192.168.1.20:8080/x"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("CheckOutbound(unapproved local) = %v, want permission denied", err)
	}

	// An unapproved request is refused by the hardened proxy before any dial,
	// but the attempt is still audited.
	if _, err := a.RequestOutbound(ctx, wasmTestPluginID, wasmrt.WASMOutboundRequest{
		Method: "GET", URL: "https://declared-only.example.test/v1",
	}); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("RequestOutbound(unapproved) = %v, want permission denied", err)
	}
	entries, err := st.ActivityEntries(ctx, store.ActivityQuery{Filter: store.LibraryFilter{AllLibraries: true, Revealed: true}, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	audited := false
	for _, e := range entries {
		if e.Action == store.ActivityPluginOutboundRequest && e.TargetID == wasmTestPluginID {
			audited = true
		}
	}
	if !audited {
		t.Fatal("outbound request attempt was not audited")
	}
}

func TestWASMSecretAdapterResolvesOnlyScopedRefs(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	dir := t.TempDir()
	scoped := plugin.ScopedCredentialRef(wasmTestPluginID, "api-key")
	if scoped == "" {
		t.Fatal("scoped credential ref empty")
	}
	// #nosec G304 -- test-only secret fixture inside t.TempDir.
	if err := os.WriteFile(filepath.Join(dir, scoped), []byte("test-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (wasmSecretAdapter{secrets: secretFiles{dir: dir}}).ResolveSecret(ctx, wasmTestPluginID, "api-key"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("nil-store ResolveSecret = %v, want permission denied", err)
	}
	a := wasmSecretAdapter{secrets: secretFiles{dir: dir}, st: st}
	if _, err := a.ResolveSecret(ctx, wasmTestPluginID, "api-key"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("ungranted ResolveSecret = %v, want permission denied", err)
	}
	if err := st.SetPluginGrant(ctx, store.PluginGrantRow{
		PluginID: wasmTestPluginID,
		Kind:     integrationhost.PermPluginSecret,
		Approved: false,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ResolveSecret(ctx, wasmTestPluginID, "api-key"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("unapproved ResolveSecret = %v, want permission denied", err)
	}
	if err := st.SetPluginGrant(ctx, store.PluginGrantRow{
		PluginID: wasmTestPluginID,
		Kind:     integrationhost.PermPluginSecret,
		Approved: true,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	got, err := a.ResolveSecret(ctx, wasmTestPluginID, "api-key")
	if err != nil || got != "test-value" {
		t.Fatalf("ResolveSecret = %q, %v", got, err)
	}
	// Another plugin cannot read the same ref name.
	if _, err := a.ResolveSecret(ctx, "other-plugin", "api-key"); err == nil {
		t.Fatal("ResolveSecret crossed plugin scope")
	}
	if _, err := a.ResolveSecret(ctx, wasmTestPluginID, "../escape"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("ResolveSecret(invalid ref) = %v, want permission denied", err)
	}
}

func TestWASMStateAdapterRoundTrip(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	a := wasmStateAdapter{store: integrationStateStore{st: st}}

	if _, ok, err := a.GetPluginState(ctx, wasmTestPluginID, "cursor"); err != nil || ok {
		t.Fatalf("GetPluginState(missing) ok=%v err=%v", ok, err)
	}
	value := json.RawMessage(`{"page":2}`)
	entry, err := a.PutPluginState(ctx, wasmTestPluginID, "cursor", value)
	if err != nil {
		t.Fatal(err)
	}
	value[0] = 'X' // the returned entry must not alias the caller's buffer
	if entry.Key != "cursor" || string(entry.Value) != `{"page":2}` || entry.UpdatedAt.IsZero() {
		t.Fatalf("PutPluginState entry = %+v", entry)
	}
	if _, err := a.PutPluginState(ctx, wasmTestPluginID, "cursor-b", json.RawMessage(`[1]`)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PutPluginState(ctx, "other-plugin", "cursor", json.RawMessage(`"x"`)); err != nil {
		t.Fatal(err)
	}
	got, ok, err := a.GetPluginState(ctx, wasmTestPluginID, "cursor")
	if err != nil || !ok || string(got.Value) != `{"page":2}` {
		t.Fatalf("GetPluginState = %+v ok=%v err=%v", got, ok, err)
	}
	list, err := a.ListPluginState(ctx, wasmTestPluginID, "cursor", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("ListPluginState = %+v, want 2 entries scoped to plugin", list)
	}
	if err := a.DeletePluginState(ctx, wasmTestPluginID, "cursor"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := a.GetPluginState(ctx, wasmTestPluginID, "cursor"); err != nil || ok {
		t.Fatalf("GetPluginState after delete ok=%v err=%v", ok, err)
	}
	if _, ok, _ := a.GetPluginState(ctx, "other-plugin", "cursor"); !ok {
		t.Fatal("delete leaked across plugins")
	}
}

func TestWASMExternalIDLookupIsRevealAndProfileFiltered(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()
	for _, add := range []struct {
		id    store.MediaID
		value string
	}{
		{f.media.ID, "tt0000001"},
		{f.otherMedia.ID, "tt0000002"},
		{f.hidden.ID, "tt0000003"},
	} {
		if err := f.st.AddMediaExternalID(ctx, add.id, "imdb", add.value); err != nil {
			t.Fatal(err)
		}
	}

	queries := []pluginsurface.ExternalIDQuery{
		{Scheme: " IMDB ", Value: "TT0000001"},
		{Scheme: "imdb", Value: "tt0000002"},
		{Scheme: "imdb", Value: "tt0000003"},
		{Scheme: "imdb", Value: "tt9999999"},
		{Scheme: "", Value: "tt0000001"},
	}
	if _, err := (wasmExternalIDLookupAdapter{}).LookupExternalIDs(ctx, wasmTestPluginID, string(f.profile.ID), queries); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("nil-store lookup = %v, want permission denied", err)
	}

	a := wasmExternalIDLookupAdapter{st: f.st}
	if _, err := a.LookupExternalIDs(ctx, wasmTestPluginID, "", queries); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("empty profile lookup = %v, want permission denied", err)
	}
	if _, err := a.LookupExternalIDs(ctx, wasmTestPluginID, string(f.profile.ID), queries); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("ungranted lookup = %v, want permission denied", err)
	}

	f.grant(t, integrationhost.PermReadCatalog, true, f.profile.ID, false)
	bound, err := a.LookupExternalIDs(ctx, wasmTestPluginID, string(f.profile.ID), queries)
	if err != nil {
		t.Fatal(err)
	}
	if len(bound) != 1 || bound["imdb:tt0000001"] != string(f.media.ID) {
		t.Fatalf("profile-bound lookup = %v, want only the bound Library's media", bound)
	}
	if !f.hasActivity(t, store.ActivityPluginCatalogRead) {
		t.Fatal("external ID lookup was not audited")
	}

	f.grant(t, integrationhost.PermReadCatalog, true, "", true)
	allLibScoped, err := a.LookupExternalIDs(ctx, wasmTestPluginID, string(f.profile.ID), queries)
	if err != nil {
		t.Fatal(err)
	}
	if len(allLibScoped) != 1 || allLibScoped["imdb:tt0000001"] != string(f.media.ID) {
		t.Fatalf("all-libraries grant narrowed by profile = %v", allLibScoped)
	}
	if _, leaked := allLibScoped["imdb:tt0000003"]; leaked {
		t.Fatalf("restricted media leaked through lookup: %v", allLibScoped)
	}
	none, err := a.LookupExternalIDs(ctx, wasmTestPluginID, string(f.profile.ID), nil)
	if err != nil || len(none) != 0 {
		t.Fatalf("empty query lookup = %v, %v", none, err)
	}
	if _, err := a.LookupExternalIDs(ctx, wasmTestPluginID, "no-such-profile", queries); err == nil {
		t.Fatal("unknown profile lookup succeeded")
	}
	if _, err := profileUnrevealedFilter(ctx, nil, ""); err == nil {
		t.Fatal("profileUnrevealedFilter(nil store) succeeded")
	}
	filter, err := profileUnrevealedFilter(ctx, f.st, "  ")
	if err != nil || !filter.AllLibraries || filter.Revealed {
		t.Fatalf("blank profile filter = %+v, %v", filter, err)
	}
}

type fakeExtensionBroker struct {
	bindings  []integrationhost.ExtensionBinding
	listErr   error
	invokeErr error
	lastReq   integrationhost.ExtensionInvokeRequest
}

func (b *fakeExtensionBroker) ListExtensions(_ context.Context, parent string) ([]integrationhost.ExtensionBinding, error) {
	if b.listErr != nil {
		return nil, b.listErr
	}
	out := make([]integrationhost.ExtensionBinding, 0, len(b.bindings))
	for _, item := range b.bindings {
		if item.ParentPluginID == parent {
			out = append(out, item)
		}
	}
	return out, nil
}

func (b *fakeExtensionBroker) InvokeExtension(_ context.Context, req integrationhost.ExtensionInvokeRequest) (integrationhost.ExtensionInvokeResponse, error) {
	b.lastReq = req
	if b.invokeErr != nil {
		return integrationhost.ExtensionInvokeResponse{}, b.invokeErr
	}
	return integrationhost.ExtensionInvokeResponse{ChildPluginID: req.ChildPluginID, Payload: json.RawMessage(`{"echo":true}`)}, nil
}

func TestCompositeExtensionBrokerMergesAndFallsBack(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	none := compositeExtensionBroker{deps: newWASMBridgeDeps(nil)}
	list, err := none.ListExtensions(ctx, "parent")
	if err != nil || len(list) != 0 {
		t.Fatalf("empty broker list = %v, %v", list, err)
	}
	if _, err := none.InvokeExtension(ctx, wasmrt.WASMExtensionInvokeRequest{ChildPluginID: "child"}); !errors.Is(err, integrationhost.ErrExtensionUnavailable) {
		t.Fatalf("empty broker invoke = %v, want ErrExtensionUnavailable", err)
	}

	deps := newWASMBridgeDeps(nil)
	deps.setHost(newEmptyWASMHost(t))
	worker := &fakeExtensionBroker{bindings: []integrationhost.ExtensionBinding{
		{ParentPluginID: "parent", ExtensionPointID: "z-point", ChildPluginID: "child-a", Interface: "iface", InterfaceVersion: "1"},
		{ParentPluginID: "parent", ExtensionPointID: "a-point", ChildPluginID: "child-b"},
		{ParentPluginID: "parent", ExtensionPointID: "a-point", ChildPluginID: "child-a"},
		{ParentPluginID: "parent", ExtensionPointID: "a-point", ChildPluginID: "child-a"},
		{ParentPluginID: "other", ExtensionPointID: "a-point", ChildPluginID: "child-c"},
	}}
	deps.setExtensionBroker(worker)
	b := compositeExtensionBroker{deps: deps}
	list, err = b.ListExtensions(ctx, "parent")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a-point/child-a", "a-point/child-b", "z-point/child-a"}
	if len(list) != len(want) {
		t.Fatalf("ListExtensions = %+v, want %v", list, want)
	}
	for i, item := range list {
		if item.ExtensionPointID+"/"+item.ChildPluginID != want[i] {
			t.Fatalf("ListExtensions[%d] = %+v, want %s", i, item, want[i])
		}
	}
	if list[2].Interface != "iface" || list[2].InterfaceVersion != "1" {
		t.Fatalf("binding fields lost: %+v", list[2])
	}

	resp, err := b.InvokeExtension(ctx, wasmrt.WASMExtensionInvokeRequest{
		ParentPluginID: "parent", ExtensionPointID: "a-point", ChildPluginID: "child-a", Input: json.RawMessage(`{"q":1}`),
	})
	if err != nil || !resp.OK || !resp.CapabilityOK || string(resp.Output) != `{"echo":true}` {
		t.Fatalf("InvokeExtension = %+v, %v", resp, err)
	}
	if worker.lastReq.ChildPluginID != "child-a" || string(worker.lastReq.Payload) != `{"q":1}` {
		t.Fatalf("worker request = %+v", worker.lastReq)
	}

	worker.invokeErr = errors.New("child failed")
	resp, err = b.InvokeExtension(ctx, wasmrt.WASMExtensionInvokeRequest{ChildPluginID: "child-a"})
	if err == nil || resp.OK || resp.Error != "child failed" {
		t.Fatalf("failing invoke = %+v, %v", resp, err)
	}
	worker.listErr = errors.New("list failed")
	if _, err := b.ListExtensions(ctx, "parent"); err == nil {
		t.Fatal("ListExtensions swallowed broker error")
	}
}

func TestIntegrationManagerWASMExtensionBroker(t *testing.T) {
	t.Parallel()
	var nilMgr *integrationManager
	if nilMgr.wasmExtensionBroker() != nil {
		t.Fatal("nil manager returned a broker")
	}
	direct := &fakeExtensionBroker{}
	m := &integrationManager{}
	m.deps.Extensions = direct
	if m.wasmExtensionBroker() != direct {
		t.Fatal("manager-level broker not returned")
	}
	workerBroker := &fakeExtensionBroker{}
	w := &integrationManager{}
	w.deps.Extensions = workerBroker
	fleet := &integrationManager{workers: map[string]*integrationManager{"nil": nil, "a": w}}
	if fleet.wasmExtensionBroker() != workerBroker {
		t.Fatal("worker broker not returned from fleet")
	}
	empty := &integrationManager{workers: map[string]*integrationManager{"a": {}}}
	if empty.wasmExtensionBroker() != nil {
		t.Fatal("brokerless fleet returned a broker")
	}
}

func TestResolveWASMGrantScope(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()

	if _, _, err := resolveWASMGrantScope(ctx, nil, wasmTestPluginID, integrationhost.PermReadCatalog); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("nil store = %v", err)
	}
	if _, _, err := resolveWASMGrantScope(ctx, f.st, wasmTestPluginID, integrationhost.PermReadCatalog); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("missing grant = %v", err)
	}
	f.grant(t, integrationhost.PermReadCatalog, false, "", true)
	if _, _, err := resolveWASMGrantScope(ctx, f.st, wasmTestPluginID, integrationhost.PermReadCatalog); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("unapproved grant = %v", err)
	}
	f.grant(t, integrationhost.PermReadCatalog, true, "", true)
	filter, profile, err := resolveWASMGrantScope(ctx, f.st, wasmTestPluginID, integrationhost.PermReadCatalog)
	if err != nil || !filter.AllLibraries || filter.Revealed || profile != "" {
		t.Fatalf("all-libraries grant = %+v, %q, %v", filter, profile, err)
	}
	if _, _, err := resolveWASMProfileGrant(ctx, f.st, wasmTestPluginID, integrationhost.PermReadCatalog); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("profile grant on all-libraries = %v", err)
	}

	f.grant(t, integrationhost.PermWriteMetadata, true, "", false)
	if _, _, err := resolveWASMGrantScope(ctx, f.st, wasmTestPluginID, integrationhost.PermWriteMetadata); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("unscoped grant = %v", err)
	}
	f.grant(t, integrationhost.PermWriteMetadata, true, f.profile.ID, false)
	// The first matching kind wins: write-markers is absent so write-metadata applies.
	filter, profile, err = resolveWASMGrantScope(ctx, f.st, wasmTestPluginID, "write-markers", integrationhost.PermWriteMetadata)
	if err != nil || filter.AllLibraries || profile != f.profile.ID || filter.ViewerProfileID != f.profile.ID {
		t.Fatalf("bound grant = %+v, %q, %v", filter, profile, err)
	}
	if len(filter.AllowedIDs) != 1 || filter.AllowedIDs[0] != f.lib.ID {
		t.Fatalf("bound grant libraries = %v, want [%s]", filter.AllowedIDs, f.lib.ID)
	}
	if _, profile, err := resolveWASMProfileGrant(ctx, f.st, wasmTestPluginID, integrationhost.PermWriteMetadata); err != nil || profile != f.profile.ID {
		t.Fatalf("profile grant = %q, %v", profile, err)
	}

	f.grant(t, integrationhost.PermReadPlaybackState, true, "missing-profile", false)
	if _, _, err := resolveWASMGrantScope(ctx, f.st, wasmTestPluginID, integrationhost.PermReadPlaybackState); err == nil {
		t.Fatal("grant bound to a missing profile resolved")
	}

	if err := f.st.SetPluginActivation(ctx, wasmTestPluginID, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveWASMGrantScope(ctx, f.st, wasmTestPluginID, integrationhost.PermReadCatalog); !errors.Is(err, integrationhost.ErrPluginDeactivated) {
		t.Fatalf("deactivated plugin = %v", err)
	}
}

func TestWASMCatalogAdapterReads(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()
	a := &wasmCatalogAdapter{st: f.st, deps: newWASMBridgeDeps(nil)}

	if _, err := a.SearchMedia(ctx, wasmTestPluginID, "", "Zephyr", 10); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("SearchMedia without grant = %v", err)
	}
	if _, _, err := a.GetMedia(ctx, wasmTestPluginID, "", string(f.media.ID)); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("GetMedia without grant = %v", err)
	}

	f.grant(t, integrationhost.PermReadCatalog, true, f.profile.ID, false)
	items, err := a.SearchMedia(ctx, wasmTestPluginID, "", "Zephyr", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != string(f.media.ID) || items[0].Title != "Zephyr Voyage" ||
		items[0].LibraryID != string(f.lib.ID) || items[0].MediaClass != string(store.MediaClassVideo) {
		t.Fatalf("SearchMedia = %+v, want only the bound Library's Zephyr Voyage", items)
	}
	if !f.hasActivity(t, store.ActivityPluginCatalogRead) {
		t.Fatal("catalog read not audited")
	}

	if err := f.st.AddMediaExternalID(ctx, f.media.ID, "imdb", "tt0000042"); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := f.st.SetMediaFields(ctx, f.media.ID, []store.MediaField{
		{Name: "mood", Type: store.EntityFieldText, Text: "calm"},
		{Name: "score", Type: store.EntityFieldNumber, Number: 8.5},
		{Name: "pinned", Type: store.EntityFieldFlag, Flag: true},
		{Name: "aired", Type: store.EntityFieldDate, Date: when},
	}); err != nil {
		t.Fatal(err)
	}
	item, found, err := a.GetMedia(ctx, wasmTestPluginID, "", string(f.media.ID))
	if err != nil || !found {
		t.Fatalf("GetMedia = %+v found=%v err=%v", item, found, err)
	}
	if item.Title != "Zephyr Voyage" || item.ExternalIDs["imdb"] != "tt0000042" {
		t.Fatalf("GetMedia item = %+v", item)
	}
	if item.Fields["mood"] != "calm" || item.Fields["score"] != 8.5 || item.Fields["pinned"] != true ||
		item.Fields["aired"] != when.Format(time.RFC3339) {
		t.Fatalf("GetMedia fields = %#v", item.Fields)
	}
	for _, id := range []store.MediaID{f.otherMedia.ID, f.hidden.ID, "no-such-media"} {
		if _, found, err := a.GetMedia(ctx, wasmTestPluginID, "", string(id)); found {
			t.Fatalf("GetMedia(%s) found out-of-scope media (err=%v)", id, err)
		}
	}
}

func TestWASMCatalogAdapterWriteMetadata(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()
	a := &wasmCatalogAdapter{st: f.st, deps: newWASMBridgeDeps(nil)}
	fields := []wasmrt.CatalogMetadataField{{Name: "mood", Type: string(store.EntityFieldText), Text: "bright"}}

	if _, err := a.WriteMetadata(ctx, wasmTestPluginID, "", []string{string(f.media.ID)}, fields); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("WriteMetadata without grant = %v", err)
	}
	f.grant(t, integrationhost.PermWriteMetadata, true, f.profile.ID, false)
	if _, err := a.WriteMetadata(ctx, wasmTestPluginID, "", []string{string(f.otherMedia.ID)}, fields); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("WriteMetadata(out of scope) = %v, want ErrTargetNotFound", err)
	}
	if _, err := a.WriteMetadata(ctx, wasmTestPluginID, "", []string{string(f.media.ID)}, []wasmrt.CatalogMetadataField{
		{Name: "aired", Type: string(store.EntityFieldDate)},
	}); err == nil || !strings.Contains(err.Error(), "requires a timestamp") {
		t.Fatalf("WriteMetadata(date without timestamp) = %v", err)
	}
	when := time.Date(2023, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600))
	batchID, err := a.WriteMetadata(ctx, wasmTestPluginID, "", []string{string(f.media.ID), string(f.media2.ID)}, []wasmrt.CatalogMetadataField{
		{Name: "mood", Type: string(store.EntityFieldText), Text: "bright"},
		{Name: "aired", Type: string(store.EntityFieldDate), Date: &when},
	})
	if err != nil || batchID == "" {
		t.Fatalf("WriteMetadata = %q, %v", batchID, err)
	}
	got, err := f.st.MediaFields(ctx, f.media2.ID, store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	written := map[string]store.MediaField{}
	for _, field := range got {
		written[field.Name] = field
	}
	if written["mood"].Text != "bright" || !written["aired"].Date.Equal(when) {
		t.Fatalf("written fields = %+v", got)
	}
	if !f.hasActivity(t, store.ActivityPluginMetadataWrite) {
		t.Fatal("metadata write not audited")
	}

	// An all-libraries grant still refuses a batch spanning two Libraries.
	f.grant(t, integrationhost.PermWriteMetadata, true, "", true)
	if _, err := a.WriteMetadata(ctx, wasmTestPluginID, "", []string{string(f.media.ID), string(f.otherMedia.ID)}, fields); err == nil ||
		!strings.Contains(err.Error(), "one Library") {
		t.Fatalf("WriteMetadata(cross-library) = %v", err)
	}
}

func TestWASMCatalogAdapterCollections(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()
	a := &wasmCatalogAdapter{st: f.st, deps: newWASMBridgeDeps(nil)}

	if _, err := a.CreateCollection(ctx, wasmTestPluginID, "", string(f.lib.ID), "Picks"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("CreateCollection without grant = %v", err)
	}
	if _, err := a.AddCollectionMedia(ctx, wasmTestPluginID, "", "c", nil); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("AddCollectionMedia without grant = %v", err)
	}
	f.grant(t, integrationhost.PermWriteCollections, true, f.profile.ID, false)
	if _, err := a.CreateCollection(ctx, wasmTestPluginID, "", string(f.otherLib.ID), "Picks"); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("CreateCollection(out of scope) = %v", err)
	}
	col, err := a.CreateCollection(ctx, wasmTestPluginID, "", string(f.lib.ID), "Picks")
	if err != nil || col.ID == "" || col.Name != "Picks" || col.LibraryID != string(f.lib.ID) || col.ItemCount != 0 {
		t.Fatalf("CreateCollection = %+v, %v", col, err)
	}
	if !f.hasActivity(t, store.ActivityPluginCollectionWrite) {
		t.Fatal("collection write not audited")
	}
	if _, err := a.AddCollectionMedia(ctx, wasmTestPluginID, "", "no-such-collection", []string{string(f.media.ID)}); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("AddCollectionMedia(missing collection) = %v", err)
	}
	if _, err := a.AddCollectionMedia(ctx, wasmTestPluginID, "", col.ID, []string{string(f.otherMedia.ID)}); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("AddCollectionMedia(out-of-scope media) = %v", err)
	}
	updated, err := a.AddCollectionMedia(ctx, wasmTestPluginID, "", col.ID, []string{string(f.media.ID), string(f.media2.ID)})
	if err != nil || updated.ID != col.ID || updated.ItemCount != 2 {
		t.Fatalf("AddCollectionMedia = %+v, %v", updated, err)
	}

	// A collection in a Library outside the bound Profile is invisible.
	foreign, err := f.st.CreateCollection(ctx, store.Collection{LibraryID: f.otherLib.ID, Name: "Foreign"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddCollectionMedia(ctx, wasmTestPluginID, "", string(foreign.ID), []string{string(f.media.ID)}); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("AddCollectionMedia(foreign collection) = %v", err)
	}
	// With an all-libraries grant the foreign collection is visible but
	// media from another Library is still refused.
	f.grant(t, integrationhost.PermWriteCollections, true, "", true)
	if _, err := a.AddCollectionMedia(ctx, wasmTestPluginID, "", string(foreign.ID), []string{string(f.media.ID)}); err == nil ||
		!strings.Contains(err.Error(), "collection's Library") {
		t.Fatalf("AddCollectionMedia(cross-library media) = %v", err)
	}
}

type recordingArtworkWriter struct {
	mu    sync.Mutex
	calls []string
}

func (w *recordingArtworkWriter) ImportArtwork(_ context.Context, id store.MediaID, slot string, data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, string(id)+"|"+slot+"|"+string(data))
	return nil
}

func TestWASMCatalogAdapterSetArtworkAndMarkers(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()
	deps := newWASMBridgeDeps(nil)
	a := &wasmCatalogAdapter{st: f.st, deps: deps}

	if err := a.SetArtwork(ctx, wasmTestPluginID, "", string(f.media.ID), "poster", []byte("img")); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("SetArtwork without writer = %v", err)
	}
	writer := &recordingArtworkWriter{}
	deps.setArtwork(writer)
	if err := a.SetArtwork(ctx, wasmTestPluginID, "", string(f.media.ID), "poster", []byte("img")); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("SetArtwork without grant = %v", err)
	}
	f.grant(t, integrationhost.PermWriteArtwork, true, f.profile.ID, false)
	if err := a.SetArtwork(ctx, wasmTestPluginID, "", string(f.otherMedia.ID), "poster", []byte("img")); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("SetArtwork(out of scope) = %v", err)
	}
	if err := a.SetArtwork(ctx, wasmTestPluginID, "", string(f.media.ID), "poster", []byte("img")); err != nil {
		t.Fatalf("SetArtwork = %v", err)
	}
	if len(writer.calls) != 1 || writer.calls[0] != string(f.media.ID)+"|poster|img" {
		t.Fatalf("artwork writer calls = %v", writer.calls)
	}
	if !f.hasActivity(t, store.ActivityPluginArtworkWrite) {
		t.Fatal("artwork write not audited")
	}

	end := 42.0
	markers := []wasmrt.CatalogMarker{{Title: "Intro", SegmentKind: "intro", StartSeconds: 1, EndSeconds: &end, Tags: []string{"auto"}}}
	if err := a.WriteMarkers(ctx, wasmTestPluginID, "", string(f.media.ID), "fixture-detect", markers); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("WriteMarkers without grant = %v", err)
	}
	f.grant(t, "write-markers", true, f.profile.ID, false)
	if err := a.WriteMarkers(ctx, wasmTestPluginID, "", string(f.otherMedia.ID), "fixture-detect", markers); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("WriteMarkers(out of scope) = %v", err)
	}
	if err := a.WriteMarkers(ctx, wasmTestPluginID, "", string(f.media.ID), "fixture-detect", []wasmrt.CatalogMarker{
		{SegmentKind: " AD ", StartSeconds: 3},
	}); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("WriteMarkers(ad) = %v", err)
	}
	if err := a.WriteMarkers(ctx, wasmTestPluginID, "", string(f.media.ID), "fixture-detect", markers); err != nil {
		t.Fatalf("WriteMarkers = %v", err)
	}
	if !f.hasActivity(t, store.ActivityPluginMetadataWrite) {
		t.Fatal("marker write not audited")
	}
}

func TestWASMPlaybackAdapter(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()
	a := &wasmPlaybackAdapter{st: f.st}

	if _, err := a.ReadPlaybackState(ctx, wasmTestPluginID, "", string(f.media.ID)); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("ReadPlaybackState without grant = %v", err)
	}
	if err := a.SetWatched(ctx, wasmTestPluginID, "", string(f.media.ID), true); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("SetWatched without grant = %v", err)
	}
	// An all-libraries grant is not enough for per-Profile playback state.
	f.grant(t, integrationhost.PermReadPlaybackState, true, "", true)
	if _, err := a.ReadPlaybackState(ctx, wasmTestPluginID, "", string(f.media.ID)); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("ReadPlaybackState with unbound grant = %v", err)
	}
	f.grant(t, integrationhost.PermReadPlaybackState, true, f.profile.ID, false)
	f.grant(t, integrationhost.PermWriteWatchState, true, f.profile.ID, false)

	if _, err := a.ReadPlaybackState(ctx, wasmTestPluginID, "", string(f.otherMedia.ID)); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("ReadPlaybackState(out of scope) = %v", err)
	}
	if err := a.SetWatched(ctx, wasmTestPluginID, "", string(f.hidden.ID), true); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("SetWatched(hidden) = %v", err)
	}
	state, err := a.ReadPlaybackState(ctx, wasmTestPluginID, "", string(f.media.ID))
	if err != nil || state.Found || state.MediaID != string(f.media.ID) {
		t.Fatalf("ReadPlaybackState(unplayed) = %+v, %v", state, err)
	}
	if err := a.SetWatched(ctx, wasmTestPluginID, "", string(f.media.ID), true); err != nil {
		t.Fatalf("SetWatched = %v", err)
	}
	state, err = a.ReadPlaybackState(ctx, wasmTestPluginID, "", string(f.media.ID))
	if err != nil || !state.Found || !state.Watched {
		t.Fatalf("ReadPlaybackState(watched) = %+v, %v", state, err)
	}
	if !f.hasActivity(t, store.ActivityPluginPlaybackStateRead) || !f.hasActivity(t, store.ActivityPluginWatchStateWrite) {
		t.Fatal("playback operations not audited")
	}
}

type fakeSurfaceService struct {
	surfaces  []pluginsurface.SurfaceDescriptor
	err       error
	queried   string
	invoked   string
	queryResp pluginsurface.QueryResponse
}

func (s *fakeSurfaceService) PluginSurfaces(context.Context, string, string, bool) ([]pluginsurface.SurfaceDescriptor, error) {
	return append([]pluginsurface.SurfaceDescriptor(nil), s.surfaces...), s.err
}

func (s *fakeSurfaceService) QueryPluginSurface(_ context.Context, pluginID string, _ pluginsurface.QueryRequest, _ bool) (pluginsurface.QueryResponse, error) {
	s.queried = pluginID
	return s.queryResp, nil
}

func (s *fakeSurfaceService) InvokePluginSurfaceAction(_ context.Context, pluginID string, _ pluginsurface.ActionRequest, _ bool) (pluginsurface.ActionResponse, error) {
	s.invoked = pluginID
	return pluginsurface.ActionResponse{OK: true, Message: "done"}, nil
}

var _ graph.PluginSurfaceService = (*fakeSurfaceService)(nil)

func TestCompositePluginSurfaceService(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)

	empty := &compositePluginSurfaceService{}
	list, err := empty.PluginSurfaces(ctx, "", "en", false)
	if err != nil || len(list) != 0 {
		t.Fatalf("empty PluginSurfaces = %v, %v", list, err)
	}
	if _, err := empty.QueryPluginSurface(ctx, "p", pluginsurface.QueryRequest{}, false); !errors.Is(err, integrationhost.ErrSurfaceUnavailable) {
		t.Fatalf("empty QueryPluginSurface = %v", err)
	}
	if _, err := empty.InvokePluginSurfaceAction(ctx, "p", pluginsurface.ActionRequest{}, false); !errors.Is(err, integrationhost.ErrSurfaceUnavailable) {
		t.Fatalf("empty InvokePluginSurfaceAction = %v", err)
	}

	workers := &fakeSurfaceService{
		surfaces: []pluginsurface.SurfaceDescriptor{
			{PluginID: "b", SurfaceID: "s", Placement: "sidebar", Order: 2},
			{PluginID: "a", SurfaceID: "t", Placement: "sidebar", Slot: "custom", Order: 2},
			{PluginID: "c", SurfaceID: "u", Placement: "search", Order: 1},
		},
		queryResp: pluginsurface.QueryResponse{Title: "from worker"},
	}
	c := &compositePluginSurfaceService{workers: workers, wasm: newEmptyWASMHost(t), store: st}
	list, err = c.PluginSurfaces(ctx, "", "en", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].PluginID != "c" || list[1].PluginID != "a" || list[2].PluginID != "b" {
		t.Fatalf("PluginSurfaces order = %+v", list)
	}
	if list[0].Slot != "search" || list[1].Slot != "custom" || list[2].Slot != "sidebar" {
		t.Fatalf("PluginSurfaces slots = %+v", list)
	}
	resp, err := c.QueryPluginSurface(ctx, "a", pluginsurface.QueryRequest{SurfaceID: "t"}, false)
	if err != nil || resp.Title != "from worker" || workers.queried != "a" {
		t.Fatalf("QueryPluginSurface fallback = %+v, %v", resp, err)
	}
	action, err := c.InvokePluginSurfaceAction(ctx, "b", pluginsurface.ActionRequest{SurfaceID: "s"}, false)
	if err != nil || !action.OK || workers.invoked != "b" {
		t.Fatalf("InvokePluginSurfaceAction fallback = %+v, %v", action, err)
	}

	workers.err = errors.New("worker list failed")
	if _, err := c.PluginSurfaces(ctx, "", "en", false); err == nil {
		t.Fatal("PluginSurfaces swallowed worker error")
	}
}

type recordingWatchedObserver struct {
	got []graph.WatchedTransition
}

func (o *recordingWatchedObserver) Watched(t graph.WatchedTransition) { o.got = append(o.got, t) }

type plainActionRunner struct{ calls []string }

func (r *plainActionRunner) RunAction(_ context.Context, pluginID, actionID string) error {
	r.calls = append(r.calls, pluginID+"/"+actionID)
	return nil
}

type inputActionRunner struct {
	plainActionRunner
	inputs map[string]string
}

func (r *inputActionRunner) RunActionWithInputs(_ context.Context, pluginID, actionID string, inputs map[string]string) error {
	r.calls = append(r.calls, pluginID+"/"+actionID+"+inputs")
	r.inputs = inputs
	return nil
}

func TestWASMBridgeEmptyHostAdapters(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)
	host := newEmptyWASMHost(t)

	// Event dispatch: nil and subscriber-less dispatchers are inert.
	var nilDispatcher *wasmEventDispatcher
	nilDispatcher.DispatchEvent(ctx, "media.added", "m", "", "", nil)
	nilDispatcher.Watched(graph.WatchedTransition{})
	d := &wasmEventDispatcher{host: host, store: st}
	d.DispatchEvent(ctx, "media.added", "m", "lib", "p", map[string]any{"k": "v"})
	d.Watched(graph.WatchedTransition{MediaID: "m"})

	obs := &recordingWatchedObserver{}
	multiWatchedObserver{nil, obs, d}.Watched(graph.WatchedTransition{MediaID: "m1", Title: "T"})
	if len(obs.got) != 1 || obs.got[0].MediaID != "m1" {
		t.Fatalf("multiWatchedObserver fan-out = %+v", obs.got)
	}

	// Action runner routing.
	var nilRunner *compositeActionRunner
	if nilRunner.HasWASMActionProvider("p") {
		t.Fatal("nil runner claims a WASM provider")
	}
	noFallback := &compositeActionRunner{wasm: host}
	if noFallback.HasWASMActionProvider("p") {
		t.Fatal("empty host claims a WASM action provider")
	}
	if err := noFallback.RunAction(ctx, "p", "a"); err == nil {
		t.Fatal("RunAction without fallback succeeded")
	}
	plain := &plainActionRunner{}
	if err := (&compositeActionRunner{fallback: plain}).RunActionWithInputs(ctx, "p", "sync", map[string]string{"x": "1"}); err != nil {
		t.Fatal(err)
	}
	if len(plain.calls) != 1 || plain.calls[0] != "p/sync" {
		t.Fatalf("plain fallback calls = %v", plain.calls)
	}
	withInputs := &inputActionRunner{}
	if err := (&compositeActionRunner{wasm: host, fallback: withInputs}).RunActionWithInputs(ctx, "p", "sync", map[string]string{"x": "1"}); err != nil {
		t.Fatal(err)
	}
	if len(withInputs.calls) != 1 || withInputs.calls[0] != "p/sync+inputs" || withInputs.inputs["x"] != "1" {
		t.Fatalf("input fallback = %v %v", withInputs.calls, withInputs.inputs)
	}

	// Webhook formatter slugs carry a deterministic hash suffix so distinct IDs
	// that normalize alike (or share a long prefix) never collide.
	slugA := string(wasmWebhookFormatSlug("com.example.foo"))
	slugB := string(wasmWebhookFormatSlug("comexample.foo"))
	if slugA == slugB || !strings.HasPrefix(slugA, "wasm-comexamplefoo-") || len(slugA) > 32 {
		t.Fatalf("webhook slug collision or invalid shape: a=%q b=%q", slugA, slugB)
	}
	longA := string(wasmWebhookFormatSlug("averyveryveryverylongpluginidentifier-a"))
	longB := string(wasmWebhookFormatSlug("averyveryveryverylongpluginidentifier-b"))
	if longA == longB || len(longA) > 32 || len(longB) > 32 {
		t.Fatalf("long webhook slug collision or length overflow: a=%q b=%q", longA, longB)
	}
	fm := &wasmWebhookFormatter{format: wasmWebhookFormatSlug("x")}
	if fm.Format() != wasmWebhookFormatSlug("x") || !strings.HasPrefix(string(fm.Format()), "wasm-x-") {
		t.Fatalf("Format() = %q", fm.Format())
	}

	// Capability scans over nil and empty hosts.
	if wasmWebhookFormatters(nil) != nil || len(wasmWebhookFormatters(host)) != 0 {
		t.Fatal("unexpected webhook formatters")
	}
	if wasmSubtitleProviders(nil) != nil || len(wasmSubtitleProviders(host)) != 0 {
		t.Fatal("unexpected subtitle providers")
	}
	if wasmSubtitleProviderIDs(nil) != nil || len(wasmSubtitleProviderIDs(host)) != 0 {
		t.Fatal("unexpected subtitle provider IDs")
	}
	subA := wasmSubtitleProviderID("com.example.foo")
	subB := wasmSubtitleProviderID("comexample.foo")
	if subA == subB || !strings.HasPrefix(subA, "wasm-comexamplefoo-") || len(subA) > 64 {
		t.Fatalf("subtitle provider ID collision or invalid shape: a=%q b=%q", subA, subB)
	}
	sp := &wasmSubtitleProvider{host: host, pluginID: "Subs.Plugin"}
	if sp.ID() != wasmSubtitleProviderID("Subs.Plugin") || !strings.HasPrefix(sp.ID(), "wasm-subsplugin-") || sp.Ready(ctx) {
		t.Fatalf("subtitle provider id=%q ready=%v", sp.ID(), sp.Ready(ctx))
	}
	if (&wasmSubtitleProvider{}).Ready(ctx) {
		t.Fatal("hostless subtitle provider ready")
	}
	parsers := map[string]scanpkg.FilenameParser{}
	if got := mergeWASMScanParsers(parsers, nil, nil); len(got) != 0 {
		t.Fatal("nil host added parsers")
	}
	if got := mergeWASMScanParsers(nil, host, nil); got != nil {
		t.Fatalf("empty host produced parsers %v", got)
	}
	if lookup := wasmDynamicScorerLookup(host, nil); lookup != nil {
		if _, _, ok := lookup("missing"); ok {
			t.Fatal("empty host resolved a dynamic scorer")
		}
	}

	// Diagnostics.
	var nilDiag *wasmDiagnosticsProvider
	if diags, err := nilDiag.PluginDiagnostics(ctx, ""); err != nil || len(diags) != 0 {
		t.Fatalf("nil diagnostics = %v, %v", diags, err)
	}
	diag := &wasmDiagnosticsProvider{host: host}
	for _, id := range []string{"", "missing"} {
		if diags, err := diag.PluginDiagnostics(ctx, id); err != nil || len(diags) != 0 {
			t.Fatalf("PluginDiagnostics(%q) = %v, %v", id, diags, err)
		}
	}

	// Hot reload and host bootstrap need an inventory.
	if _, err := (&wasmHotReloader{host: host}).ApplyStagedPlugins(ctx); err == nil {
		t.Fatal("hot reloader without inventory succeeded")
	}
	h, deps, unsub, err := initWASMHost(ctx, nil, nil, st, secretFiles{}, nil, nil)
	if h != nil || deps != nil || unsub != nil || err != nil {
		t.Fatalf("initWASMHost(nil inventory) = %v %v %v %v", h, deps, unsub != nil, err)
	}
	registerWASMOutboundDeclarations(ctx, nil, nil, nil)
	registerWASMOutboundDeclarations(ctx, host, integrationLifecycle(st), nil)

	// Schedules.
	if registerWASMSchedules(nil, nil, nil, st, nil) != nil {
		t.Fatal("registerWASMSchedules(nil host) returned a reconciler")
	}
	var nilRec *wasmScheduleReconciler
	if err := nilRec.Reconcile(ctx, time.Now()); err != nil {
		t.Fatalf("nil reconciler = %v", err)
	}
	rec := registerWASMSchedules(host, schedulepkg.NewService(st), jobs.NewRegistry(st, "wasm-test"), st, nil)
	if rec == nil {
		t.Fatal("registerWASMSchedules returned nil")
	}
	if len(rec.active) != 0 {
		t.Fatalf("empty host scheduled %v", rec.active)
	}
	if err := rec.Reconcile(ctx, time.Now()); err != nil {
		t.Fatalf("Reconcile = %v", err)
	}
}

func TestWASMCatalogAdapterProfileBoundary(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()
	deps := newWASMBridgeDeps(nil)
	writer := &recordingArtworkWriter{}
	deps.setArtwork(writer)
	a := &wasmCatalogAdapter{st: f.st, deps: deps}

	otherProfile, err := f.st.CreateProfile(ctx, "Other Viewer", store.ProfileAdult, store.LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	otherProfile, err = f.st.SetProfileLibraries(ctx, otherProfile.ID, []store.LibraryID{f.otherLib.ID})
	if err != nil {
		t.Fatal(err)
	}

	// (a) AllLibraries: true grant + restricted caller profileID cannot read or mutate outside profile's libraries.
	f.grant(t, integrationhost.PermReadCatalog, true, "", true)
	f.grant(t, integrationhost.PermWriteMetadata, true, "", true)
	f.grant(t, integrationhost.PermWriteCollections, true, "", true)
	f.grant(t, integrationhost.PermWriteArtwork, true, "", true)
	f.grant(t, "write-markers", true, "", true)

	items, err := a.SearchMedia(ctx, wasmTestPluginID, string(f.profile.ID), "Zephyr", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != string(f.media.ID) {
		t.Fatalf("restricted SearchMedia = %+v, want only %s", items, f.media.ID)
	}
	if _, found, err := a.GetMedia(ctx, wasmTestPluginID, string(f.profile.ID), string(f.otherMedia.ID)); err != nil || found {
		t.Fatalf("restricted GetMedia(otherLib) found=%v err=%v, want false/nil", found, err)
	}
	if _, found, err := a.GetMedia(ctx, wasmTestPluginID, string(f.profile.ID), string(f.hidden.ID)); err != nil || found {
		t.Fatalf("restricted GetMedia(hidden) found=%v err=%v, want false/nil", found, err)
	}
	if _, found, err := a.GetMedia(ctx, wasmTestPluginID, string(f.profile.ID), string(f.media.ID)); err != nil || !found {
		t.Fatalf("restricted GetMedia(allowed) found=%v err=%v, want true/nil", found, err)
	}

	fields := []wasmrt.CatalogMetadataField{{Name: "mood", Type: string(store.EntityFieldText), Text: "scoped"}}
	if _, err := a.WriteMetadata(ctx, wasmTestPluginID, string(f.profile.ID), []string{string(f.otherMedia.ID)}, fields); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("restricted WriteMetadata(otherLib) = %v, want ErrTargetNotFound", err)
	}
	if _, err := a.CreateCollection(ctx, wasmTestPluginID, string(f.profile.ID), string(f.otherLib.ID), "Blocked"); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("restricted CreateCollection(otherLib) = %v, want ErrTargetNotFound", err)
	}
	foreignCol, err := f.st.CreateCollection(ctx, store.Collection{LibraryID: f.otherLib.ID, Name: "Foreign"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.AddCollectionMedia(ctx, wasmTestPluginID, string(f.profile.ID), string(foreignCol.ID), []string{string(f.otherMedia.ID)}); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("restricted AddCollectionMedia(otherLib) = %v, want ErrTargetNotFound", err)
	}
	if err := a.SetArtwork(ctx, wasmTestPluginID, string(f.profile.ID), string(f.otherMedia.ID), "poster", []byte("img")); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("restricted SetArtwork(otherLib) = %v, want ErrTargetNotFound", err)
	}
	if err := a.WriteMarkers(ctx, wasmTestPluginID, string(f.profile.ID), string(f.otherMedia.ID), "m", []wasmrt.CatalogMarker{{SegmentKind: "intro", StartSeconds: 1}}); !errors.Is(err, integrationhost.ErrTargetNotFound) {
		t.Fatalf("restricted WriteMarkers(otherLib) = %v, want ErrTargetNotFound", err)
	}

	// Audit entry records the acting caller profileID.
	entries, err := f.st.ActivityEntries(ctx, store.ActivityQuery{
		Filter: store.LibraryFilter{AllLibraries: true, Revealed: true},
		Limit:  50,
	})
	if err != nil {
		t.Fatal(err)
	}
	foundAuditProfile := false
	for _, e := range entries {
		if e.Action == store.ActivityPluginCatalogRead && e.TargetID == wasmTestPluginID && e.ProfileID == f.profile.ID {
			foundAuditProfile = true
			break
		}
	}
	if !foundAuditProfile {
		t.Fatal("expected catalog read audit entry to record callerProfileID")
	}

	// (c) Background task (callerProfileID == "") with AllLibraries: true and NO BoundProfileID
	// still accesses all unrevealed libraries (never restricted hidden lib).
	bgItems, err := a.SearchMedia(ctx, wasmTestPluginID, "", "Zephyr", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(bgItems) != 2 {
		t.Fatalf("background SearchMedia = %+v, want 2 unrevealed Zephyr items", bgItems)
	}
	for _, it := range bgItems {
		if it.ID == string(f.hidden.ID) {
			t.Fatalf("background SearchMedia leaked restricted item %s", it.ID)
		}
	}

	// (d) AllLibraries: true + BoundProfileID != "" is rejected by the store AND,
	// as defense-in-depth, narrowWASMGrantFilter never widens it beyond BoundProfileID.
	if err := f.st.SetPluginGrant(ctx, store.PluginGrantRow{
		PluginID: wasmTestPluginID, Kind: integrationhost.PermReadCatalog, Approved: true,
		BoundProfileID: f.profile.ID, AllLibraries: true,
	}, time.Now()); !errors.Is(err, store.ErrGrantScopeConflict) {
		t.Fatalf("SetPluginGrant(AllLibraries+BoundProfileID) = %v, want ErrGrantScopeConflict", err)
	}
	narrowed, boundProf, err := narrowWASMGrantFilter(ctx, f.st, store.PluginGrantRow{
		PluginID: wasmTestPluginID, Kind: integrationhost.PermReadCatalog, Approved: true,
		BoundProfileID: f.profile.ID, AllLibraries: true,
	})
	if err != nil || narrowed.AllLibraries || narrowed.Revealed || boundProf != f.profile.ID || narrowed.ViewerProfileID != f.profile.ID {
		t.Fatalf("narrowWASMGrantFilter(AllLibraries+BoundProfileID) = (%+v, %q, %v)", narrowed, boundProf, err)
	}
	if len(narrowed.AllowedIDs) != 1 || narrowed.AllowedIDs[0] != f.lib.ID {
		t.Fatalf("narrowWASMGrantFilter allowed libs = %v, want [%s]", narrowed.AllowedIDs, f.lib.ID)
	}
	if _, err := f.st.Media(ctx, f.otherMedia.ID, narrowed); err == nil {
		t.Fatal("narrowed grant allowed reading otherLib media")
	}
	if _, err := f.st.Media(ctx, f.hidden.ID, narrowed); err == nil {
		t.Fatal("narrowed grant allowed reading restricted hidden media")
	}

	// (b) Mismatched boundProfile != callerProfileID fails closed with ErrPermissionDenied.
	f.grant(t, integrationhost.PermReadCatalog, true, f.profile.ID, false)
	if _, err := a.SearchMedia(ctx, wasmTestPluginID, string(otherProfile.ID), "Zephyr", 10); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("mismatched SearchMedia = %v, want ErrPermissionDenied", err)
	}
	if _, _, err := a.GetMedia(ctx, wasmTestPluginID, string(otherProfile.ID), string(f.media.ID)); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("mismatched GetMedia = %v, want ErrPermissionDenied", err)
	}
	f.grant(t, integrationhost.PermWriteMetadata, true, f.profile.ID, false)
	if _, err := a.WriteMetadata(ctx, wasmTestPluginID, string(otherProfile.ID), []string{string(f.media.ID)}, fields); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("mismatched WriteMetadata = %v, want ErrPermissionDenied", err)
	}
}

var (
	bridgeGuestOnce sync.Once
	bridgeGuestWASM []byte
	bridgeGuestErr  error
)

func compileBridgeGuestWASM(t *testing.T) []byte {
	t.Helper()
	bridgeGuestOnce.Do(func() {
		dir, err := os.MkdirTemp("", "wasm-bridge-guest-*")
		if err != nil {
			bridgeGuestErr = err
			return
		}
		defer os.RemoveAll(dir)
		const src = `package main

import (
	"encoding/json"
	"io"
	"os"
)

type req struct {
	Operation string            ` + "`json:\"operation\"`" + `
	Config    map[string]string ` + "`json:\"config\"`" + `
	Payload   json.RawMessage   ` + "`json:\"payload\"`" + `
}

type resp struct {
	OK   bool ` + "`json:\"ok\"`" + `
	Data any  ` + "`json:\"data\"`" + `
}

func main() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(1)
	}
	var r req
	if err := json.Unmarshal(raw, &r); err != nil {
		os.Exit(1)
	}
	lib := r.Config["lib"]
	var data any
	switch r.Operation {
	case "parse_filename_batch":
		var p struct {
			Items []struct {
				Path string ` + "`json:\"path\"`" + `
			} ` + "`json:\"items\"`" + `
		}
		_ = json.Unmarshal(r.Payload, &p)
		results := make([]map[string]any, len(p.Items))
		for i, it := range p.Items {
			results[i] = map[string]any{
				"matched": lib != "lib-decline",
				"parsed":  map[string]any{"title": lib + ":" + it.Path},
			}
		}
		data = map[string]any{"results": results}
	case "score_candidate_batch":
		var p struct {
			Items []json.RawMessage ` + "`json:\"items\"`" + `
		}
		_ = json.Unmarshal(r.Payload, &p)
		scores := make([]float64, len(p.Items))
		for i := range p.Items {
			if lib == "lib-score" {
				scores[i] = 0.91 - float64(i)*0.1
			} else {
				scores[i] = 0.25
			}
		}
		data = map[string]any{"scores": scores}
	case "metadata_search":
		data = map[string]any{
			"candidates": []map[string]any{{
				"externalID": "ext-1",
				"scheme":     "demo",
				"title":      lib + ":Found Title",
				"year":       2024,
				"score":      0.95,
			}},
		}
	case "metadata_fetch":
		data = map[string]any{
			"externalID":  "ext-1",
			"title":       lib + ":Fetched Title",
			"year":        2024,
			"externalIDs": map[string]string{"demo": "ext-1"},
			"fields": []map[string]any{
				{"name": "tagline", "type": "text", "text": "hello"},
				{"name": "homepage", "type": "url", "text": "https://example.test"},
				{"name": "rating", "type": "number", "number": 8.5},
				{"name": "featured", "type": "flag", "flag": true},
				{"name": "released", "type": "date", "text": "2024-06-15"},
				{"name": "bad_date", "type": "date", "text": "not-a-date"},
				{"name": "unknown_kind", "type": "mystery", "text": "ignored"},
			},
			"tags": []string{"indie"},
		}
	default:
		data = map[string]any{}
	}
	_ = json.NewEncoder(os.Stdout).Encode(resp{OK: true, Data: data})
}
`
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module bridgeguest\n\ngo 1.24\n"), 0o600); err != nil {
			bridgeGuestErr = err
			return
		}
		srcPath := filepath.Join(dir, "main.go")
		if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
			bridgeGuestErr = err
			return
		}
		outPath := filepath.Join(dir, "plugin.wasm")
		cmd := exec.Command("go", "build", "-o", outPath, srcPath) // #nosec G204 -- test compiles wasm fixture
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			bridgeGuestErr = errors.New("compile bridge guest wasm: " + err.Error() + "\n" + string(out))
			return
		}
		bridgeGuestWASM, bridgeGuestErr = os.ReadFile(outPath) // #nosec G304 -- test TempDir output
	})
	if bridgeGuestErr != nil {
		t.Fatal(bridgeGuestErr)
	}
	return bridgeGuestWASM
}

func TestWASMBridgeBatchParserScorerAndCustomMetadata(t *testing.T) {
	// Not parallel: the plugin parser has a wall-clock limit that a loaded machine can miss.
	ctx := t.Context()
	wasmBytes := compileBridgeGuestWASM(t)

	var (
		mu          sync.Mutex
		seenLib     []string
		seenProfile []string
	)
	host, err := wasmrt.NewHost(ctx, wasmrt.HostOptions{
		ConfigLookup: func(callCtx context.Context, _ sdk.ID, libraryID string) (map[string]string, error) {
			mu.Lock()
			seenLib = append(seenLib, libraryID)
			seenProfile = append(seenProfile, wasmrt.ProfileIDFromContext(callCtx))
			mu.Unlock()
			return map[string]string{"lib": libraryID}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	t.Cleanup(func() { _ = host.Close(context.Background()) })

	manifest := plugin.BFPManifest{
		PluginID:        "bridge-addon",
		Runtime:         plugin.BFPRuntimeWasmWASIV1,
		ABIVersion:      plugin.BFPABIVersion,
		Capabilities:    []string{"parser", "scorer", "metadata"},
		ScorerThreshold: 0.85,
	}
	if err := host.LoadModule(ctx, "bridge-addon", manifest, wasmBytes); err != nil {
		t.Fatalf("LoadModule: %v", err)
	}

	// 1. Dynamic library-scoped batch parser uses parse_filename_batch once per flat dir.
	parserLookup := wasmDynamicParserLookup(host, nil)
	parser, ok := parserLookup("bridge-addon", "lib-parse")
	if !ok {
		t.Fatal("expected dynamic parser for bridge-addon")
	}
	dirParser, ok := parser.(scanpkg.DirectoryFilenameParser)
	if !ok {
		t.Fatal("expected wasmScanParser to implement scan.DirectoryFilenameParser")
	}
	parsed, reason, handled := dirParser.ParseDirectory("/media", map[string]scanpkg.ParseProbe{
		"/media/b.mkv": {},
		"/media/a.mkv": {},
	}, false)
	if !handled || reason != "" || len(parsed) != 2 {
		t.Fatalf("ParseDirectory = (%+v, %q, %v)", parsed, reason, handled)
	}
	if parsed["/media/a.mkv"].Title != "lib-parse:/media/a.mkv" || parsed["/media/b.mkv"].Title != "lib-parse:/media/b.mkv" {
		t.Fatalf("unexpected batch parsed titles: %+v", parsed)
	}
	declining, ok := parserLookup("bridge-addon", "lib-decline")
	if !ok {
		t.Fatal("missing declining parser")
	}
	if _, _, handled := declining.(scanpkg.DirectoryFilenameParser).ParseDirectory("/media", map[string]scanpkg.ParseProbe{
		"/media/a.mkv": {}, "/media/b.mkv": {},
	}, false); handled {
		t.Fatal("unmatched batch must allow single-file fallback")
	}
	if _, _, handled := dirParser.ParseDirectory("/media", nil, false); handled {
		t.Fatal("empty ParseDirectory should return handled=false")
	}
	if _, _, handled := dirParser.ParseDirectory("/media", map[string]scanpkg.ParseProbe{"/media/a.mkv": {}}, true); handled {
		t.Fatal("ParseDirectory with subdirs should return handled=false")
	}

	// 2. Dynamic library-scoped batch scorer uses score_candidate_batch once per slice.
	scorerLookup := wasmDynamicScorerLookup(host, nil)
	scorer, threshold, ok := scorerLookup("bridge-addon")
	if !ok || threshold != 0.85 {
		t.Fatalf("scorerLookup = (%T, %v, %v)", scorer, threshold, ok)
	}
	batchScorer, ok := scorer.(identify.BatchMatchScorer)
	if !ok {
		t.Fatal("expected wasmMatchScorer to implement identify.BatchMatchScorer")
	}
	scores := batchScorer.ScoreBatch(ctx, "lib-score", []plugin.Candidate{{ID: "c1"}, {ID: "c2"}}, plugin.ParsedMedia{})
	if len(scores) != 2 || scores[0] < 0.90 || scores[1] < 0.80 || scores[1] > 0.82 {
		t.Fatalf("ScoreBatch = %v, want ~[0.91, 0.81]", scores)
	}

	// 3. Custom metadata source passes libraryID and profileID and converts typed fields cleanly.
	meta := &wasmCustomMetadataSource{host: host}
	if !meta.HasMetadataProvider("bridge-addon") || meta.HasMetadataProvider("other") {
		t.Fatal("HasMetadataProvider returned unexpected result")
	}
	metaCtx := wasmrt.WithProfileID(ctx, "profile-user-42")
	cands, err := meta.SearchMetadata(metaCtx, "lib-meta", "bridge-addon", "Query", 2024, "video", nil)
	if err != nil || len(cands) != 1 || cands[0].Title != "lib-meta:Found Title" {
		t.Fatalf("SearchMetadata = (%+v, %v)", cands, err)
	}
	doc, err := meta.FetchMetadata(metaCtx, "lib-meta", "bridge-addon", "ext-1", "demo", "m1", "en")
	if err != nil || doc.Title != "lib-meta:Fetched Title" || doc.ExternalIDs["demo"] != "ext-1" {
		t.Fatalf("FetchMetadata = (%+v, %v)", doc, err)
	}
	byName := map[string]store.MediaField{}
	for _, f := range doc.Fields {
		byName[f.Name] = f
	}
	if len(byName) != 5 {
		t.Fatalf("expected 5 valid converted fields (bad_date and unknown_kind dropped), got %+v", doc.Fields)
	}
	if byName["tagline"].Type != store.EntityFieldText || byName["tagline"].Text != "hello" {
		t.Fatalf("tagline = %+v", byName["tagline"])
	}
	if byName["homepage"].Type != store.EntityFieldURL || byName["homepage"].Text != "https://example.test" {
		t.Fatalf("homepage = %+v", byName["homepage"])
	}
	if byName["rating"].Type != store.EntityFieldNumber || byName["rating"].Number != 8.5 {
		t.Fatalf("rating = %+v", byName["rating"])
	}
	if byName["featured"].Type != store.EntityFieldFlag || !byName["featured"].Flag {
		t.Fatalf("featured = %+v", byName["featured"])
	}
	if byName["released"].Type != store.EntityFieldDate || byName["released"].Date.Format("2006-01-02") != "2024-06-15" {
		t.Fatalf("released = %+v", byName["released"])
	}

	// Verify batch operations each ran once with the expected libraryIDs.
	if diag, ok := host.Diagnostics("bridge-addon"); !ok || diag.TotalCalls != 5 {
		t.Fatalf("expected exactly 5 total WASM calls (2 batch parses, 1 batch score, 1 search, 1 fetch), got %+v (ok=%v)", diag, ok)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, want := range []string{"lib-parse", "lib-decline", "lib-score", "lib-meta"} {
		if !slices.Contains(seenLib, want) {
			t.Fatalf("expected ConfigLookup to observe libraryID %q, got %v", want, seenLib)
		}
	}
	if !slices.Contains(seenProfile, "profile-user-42") {
		t.Fatalf("expected ConfigLookup to observe profileID %q, got %v", "profile-user-42", seenProfile)
	}
}

func TestWASMWebhookFormattersLegacyAliasAndCollisionSafety(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	wasmBytes := compileBridgeGuestWASM(t)
	host := newEmptyWASMHost(t)
	makeManifest := func(id string) plugin.BFPManifest {
		return plugin.BFPManifest{
			PluginID:     id,
			Runtime:      plugin.BFPRuntimeWasmWASIV1,
			ABIVersion:   plugin.BFPABIVersion,
			Capabilities: []string{"webhook"},
		}
	}
	if err := host.LoadModule(ctx, "solo-hook", makeManifest("solo-hook"), wasmBytes); err != nil {
		t.Fatal(err)
	}
	if err := host.LoadModule(ctx, "com.example.foo", makeManifest("com.example.foo"), wasmBytes); err != nil {
		t.Fatal(err)
	}
	if err := host.LoadModule(ctx, "comexample.foo", makeManifest("comexample.foo"), wasmBytes); err != nil {
		t.Fatal(err)
	}

	fmts := wasmWebhookFormatters(host)
	got := make([]webhook.Format, 0, len(fmts))
	for _, f := range fmts {
		got = append(got, f.Format())
	}
	// Unambiguous plugin keeps BOTH its hash-suffixed slug and unsuffixed legacy alias.
	if !slices.Contains(got, wasmWebhookFormatSlug("solo-hook")) || !slices.Contains(got, wasmLegacyWebhookFormatSlug("solo-hook")) {
		t.Fatalf("expected solo-hook hashed + legacy alias, got %v", got)
	}
	// Colliding plugins get ONLY distinct hash-suffixed slugs, never the ambiguous legacy slug.
	if !slices.Contains(got, wasmWebhookFormatSlug("com.example.foo")) || !slices.Contains(got, wasmWebhookFormatSlug("comexample.foo")) {
		t.Fatalf("expected distinct hashed slugs for colliding plugins, got %v", got)
	}
	if slices.Contains(got, wasmLegacyWebhookFormatSlug("com.example.foo")) {
		t.Fatalf("ambiguous legacy slug must not be registered: %v", got)
	}

	// A plugin whose legacy slug collides with another plugin's primary
	// hash-suffixed slug (e.g. "x" -> "wasm-x-<hash>" vs "x-<hash>") must not
	// emit a duplicate slug.
	collisionID := sdk.ID(strings.TrimPrefix(string(wasmWebhookFormatSlug("x")), "wasm-"))
	collisionHost := newEmptyWASMHost(t)
	if err := collisionHost.LoadModule(ctx, "x", makeManifest("x"), wasmBytes); err != nil {
		t.Fatal(err)
	}
	if err := collisionHost.LoadModule(ctx, collisionID, makeManifest(string(collisionID)), wasmBytes); err != nil {
		t.Fatal(err)
	}
	reg := webhook.NewFormatterRegistry()
	for _, f := range wasmWebhookFormatters(collisionHost) {
		if err := reg.Register(f); err != nil {
			t.Fatalf("duplicate or invalid webhook formatter registration for %q: %v", f.Format(), err)
		}
	}
}

type staticWebhookFormatter struct{ format webhook.Format }

func (f staticWebhookFormatter) Format() webhook.Format { return f.format }
func (f staticWebhookFormatter) Render(ep webhook.Endpoint, _ webhook.Notification) (webhook.RenderedRequest, error) {
	return webhook.RenderedRequest{Method: http.MethodPost, URL: ep.URL, Body: []byte("static")}, nil
}

type staticSubtitleProvider struct{ id string }

func (p staticSubtitleProvider) ID() string                 { return p.id }
func (p staticSubtitleProvider) Ready(context.Context) bool { return true }
func (p staticSubtitleProvider) Search(context.Context, subtitlesearch.Query) ([]subtitlesearch.Result, error) {
	return nil, nil
}
func (p staticSubtitleProvider) Download(context.Context, string) ([]byte, error) { return nil, nil }

func stageTestWASMBFP(t *testing.T, inv *plugin.Inventory, pluginID, version string, caps []string, wasmBytes []byte) {
	t.Helper()
	bundle := sdk.Bundle{
		ID:           sdk.ID(pluginID),
		Version:      version,
		SDKFloor:     sdk.Version,
		SDKCeiling:   sdk.Version,
		DisplayName:  sdk.LocaleString{"en": pluginID},
		MediaLabel:   sdk.LocaleString{"en": "Entry"},
		MediaClasses: []string{"video"},
		Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
	}
	artifact, err := plugin.BuildBFPWithOptions(bundle, wasmBytes, caps, plugin.BFPBuildOptions{
		Outbound: []string{"https://addon.example.test"},
	})
	if err != nil {
		t.Fatalf("BuildBFP(%s): %v", pluginID, err)
	}
	sum := sha256.Sum256(artifact)
	if _, err := inv.Stage(plugin.StageBundleRequest{
		Artifact: artifact,
		Origin:   plugin.BundleOriginSideloaded,
		Confirmation: &plugin.StageConfirmation{
			Origin:         plugin.BundleOriginSideloaded,
			PluginID:       bundle.ID,
			Version:        bundle.Version,
			ArtifactSHA256: hex.EncodeToString(sum[:]),
		},
	}); err != nil {
		t.Fatalf("Stage(%s): %v", pluginID, err)
	}
}

func TestWASMHotReloaderUpdatesSubtitleAndWebhookRegistries(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)
	wasmBytes := compileBridgeGuestWASM(t)
	inv, err := plugin.OpenInventory(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("OpenInventory: %v", err)
	}
	host := newEmptyWASMHost(t)
	deps := newWASMBridgeDeps(nil)

	// Live subtitle service with a built-in static provider ("opensubtitles").
	subReg := subtitlesearch.NewProviderRegistry()
	subSvc := subtitlesearch.NewServiceWithRegistry(subReg, nil, nil, "Beamfall test", staticSubtitleProvider{id: "opensubtitles"})

	// Webhook manager with a non-wasm static custom formatter.
	dir := t.TempDir()
	whMgr, err := webhook.OpenManager(webhook.ManagerOptions{
		ConfigPath: filepath.Join(dir, "endpoints.json"),
		StatePath:  filepath.Join(dir, "state.json"),
		Secrets:    &memWebhookSecrets{values: map[string]string{}},
		Events:     st,
		Formatters: []webhook.Formatter{staticWebhookFormatter{format: "static-fmt"}},
	})
	if err != nil {
		t.Fatalf("webhook.OpenManager: %v", err)
	}

	reloader := &wasmHotReloader{
		inventory: inv,
		host:      host,
		store:     st,
		deps:      deps,
		subtitles: subSvc,
		webhooks:  whMgr,
	}

	wantSubID := wasmSubtitleProviderID("alpha-addon")
	wantHookFmt := wasmWebhookFormatSlug("alpha-addon")
	stageTestWASMBFP(t, inv, "alpha-addon", "1.0.0", []string{"subtitle", "webhook", "outbound"}, wasmBytes)
	res, err := reloader.ApplyStagedPlugins(ctx)
	if err != nil || !res.Applied {
		t.Fatalf("ApplyStagedPlugins(alpha) = (%+v, %v)", res, err)
	}
	if !slices.Contains(subReg.IDs(), wantSubID) {
		t.Fatalf("expected %s in subtitle registry, got %v", wantSubID, subReg.IDs())
	}
	subStatuses := subSvc.Status(ctx)
	hasBuiltin := false
	for _, s := range subStatuses {
		if s.ID == "opensubtitles" {
			hasBuiltin = true
		}
	}
	if !hasBuiltin {
		t.Fatalf("built-in opensubtitles lost after hot reload: %+v", subStatuses)
	}
	whFormats := whMgr.Formats()
	if !slices.Contains(whFormats, webhook.Format("static-fmt")) || !slices.Contains(whFormats, wantHookFmt) {
		t.Fatalf("unexpected webhook formats after hot reload: %v", whFormats)
	}

	// Disable alpha-addon and apply: alpha-addon entries are dropped, built-ins remain intact.
	if err := st.SetPluginActivation(ctx, "alpha-addon", false, time.Now().UTC()); err != nil {
		t.Fatalf("SetPluginActivation: %v", err)
	}
	if _, err := reloader.ApplyStagedPlugins(ctx); err != nil {
		t.Fatalf("ApplyStagedPlugins(disable alpha): %v", err)
	}
	if slices.Contains(subReg.IDs(), wantSubID) {
		t.Fatalf("expected %s removed from subtitle registry, got %v", wantSubID, subReg.IDs())
	}
	if slices.Contains(whMgr.Formats(), wantHookFmt) {
		t.Fatalf("expected %s removed from webhook formats, got %v", wantHookFmt, whMgr.Formats())
	}
	if !slices.Contains(whMgr.Formats(), webhook.Format("static-fmt")) {
		t.Fatalf("static-fmt should remain intact after wasm unload: %v", whMgr.Formats())
	}
}

type memWebhookSecrets struct{ values map[string]string }

func (m *memWebhookSecrets) Secret(ref string) (string, error) {
	v, ok := m.values[ref]
	if !ok {
		return "", errors.New("missing secret")
	}
	return v, nil
}
func (m *memWebhookSecrets) SetSecret(ref, value string) error {
	if value == "" {
		delete(m.values, ref)
		return nil
	}
	m.values[ref] = value
	return nil
}

func TestWASMCatalogAdapterEnforcesProfileRatingLimitsAndAccessGrants(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()
	f.st.SetCertificationScales(map[string][]string{
		"fixture.plugin": {"G", "PG", "PG-13", "R", "NC-17"},
	})
	managed, err := f.st.CreateProfile(ctx, "Managed Kid", store.ProfileManaged, store.LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	managed, err = f.st.SetProfileLibraries(ctx, managed.ID, []store.LibraryID{f.lib.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.SetProfileCertificationCeiling(ctx, managed.ID, store.ProfileCertificationCeiling{
		PluginID: "fixture.plugin",
		Ceiling:  "PG",
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetMediaFields(ctx, f.media.ID, []store.MediaField{
		{Name: "certification", Type: store.EntityFieldText, Text: "R"},
	}); err != nil {
		t.Fatal(err)
	}
	f.grant(t, integrationhost.PermReadCatalog, true, "", true)
	a := &wasmCatalogAdapter{st: f.st, deps: newWASMBridgeDeps(nil)}

	if _, found, err := a.GetMedia(ctx, wasmTestPluginID, string(managed.ID), string(f.media.ID)); err != nil || found {
		t.Fatalf("GetMedia above rating ceiling = (found=%v, err=%v), want hidden", found, err)
	}
	items, err := a.SearchMedia(ctx, wasmTestPluginID, string(managed.ID), "Zephyr", 10)
	if err != nil {
		t.Fatalf("SearchMedia: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("SearchMedia returned %+v above rating ceiling, want 0", items)
	}

	// Access grant on media unblocks it for that managed profile.
	now := time.Now().UTC()
	req, err := f.st.CreateAccessRequest(ctx, store.AccessRequestInput{
		ProfileID: managed.ID,
		MediaID:   f.media.ID,
		Now:       now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.ResolveAccessRequest(ctx, req.ID, f.profile.ID, store.AccessVerdictGranted, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := a.GetMedia(ctx, wasmTestPluginID, string(managed.ID), string(f.media.ID)); err != nil || !found {
		t.Fatalf("GetMedia with explicit access grant = (found=%v, err=%v), want found=true", found, err)
	}
}
