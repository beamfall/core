package graph

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/apptest/plugintest"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// Live Library projection fixture plugins (CORE-4128). liveGraphPlugin is a
// built-in acquisition-adjacent live-source bundle, the shape plugin-livetv has.
const (
	liveAdultPlugin     = "live-adult"
	liveCommunityPlugin = "live-community"
	liveUnservedPlugin  = "live-unserved"
	livePlainPlugin     = "live-plain"
	liveMissingPlugin   = "live-missing"
	liveFixtureLocator  = "tuner-secret/locator-77"
)

// fakeLiveLibraryServer stands in for the app's live tune path: it serves
// every Library whose plugin is not in unserved, and records each Library it
// was asked about so a test can prove hidden Libraries are never probed.
type fakeLiveLibraryServer struct {
	st       *store.Store
	unserved map[string]bool
	err      error

	mu    sync.Mutex
	asked []store.LibraryID
}

func (f *fakeLiveLibraryServer) ServesLiveLibrary(ctx context.Context, libraryID store.LibraryID) (bool, error) {
	f.mu.Lock()
	f.asked = append(f.asked, libraryID)
	f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	pluginID, err := f.st.LibraryPluginID(ctx, libraryID)
	if err != nil || pluginID == "" {
		return false, err
	}
	return !f.unserved[pluginID], nil
}

func (f *fakeLiveLibraryServer) wasAsked(libraryID store.LibraryID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.asked, libraryID)
}

type liveLibrariesFixture struct {
	st     *store.Store
	h      *Handler
	server *fakeLiveLibraryServer
	ids    map[string]store.LibraryID
}

func liveLibraryBundle(id, sensitivity string, live bool) plugin.Bundle {
	bundle := plugin.Bundle{
		ID:               plugin.ID(id),
		Version:          "1.0.0",
		DisplayName:      plugin.L(id),
		MediaLabel:       plugin.L("Channel"),
		MediaClasses:     []string{"video"},
		StoreSensitivity: sensitivity,
		Layouts:          []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
	}
	if live {
		bundle.FeatureEligibility = []string{plugin.FeatureLiveSource}
	}
	return plugintest.Compatible(bundle)
}

// newLiveLibrariesFixture builds one Library per projection case, each with a
// one-source lineup unless noted, all granted to profile-default.
func newLiveLibrariesFixture(t *testing.T) *liveLibrariesFixture {
	t.Helper()
	st := storetest.Open(t)
	registry, err := plugin.NewInventoryRegistry(
		[]plugin.Bundle{
			liveLibraryBundle(liveGraphPlugin, liveStoreAdmittedSensitivity, true),
			liveLibraryBundle(liveAdultPlugin, "adult", true),
			liveLibraryBundle(liveCommunityPlugin, "", true),
			liveLibraryBundle(liveUnservedPlugin, "", true),
			liveLibraryBundle(livePlainPlugin, "", false),
		},
		map[plugin.ID]bool{liveGraphPlugin: true, liveAdultPlugin: true, liveUnservedPlugin: true, livePlainPlugin: true},
		map[plugin.ID]plugin.PluginStanding{
			liveCommunityPlugin: {Provenance: plugin.ProvenanceThirdParty, TrustState: plugin.PluginTrusted},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st),
		st,
		registry,
	)
	f := &liveLibrariesFixture{
		st:     st,
		h:      h,
		server: &fakeLiveLibraryServer{st: st, unserved: map[string]bool{liveUnservedPlugin: true}},
		ids:    map[string]store.LibraryID{},
	}
	h.SetLiveLibraryServer(f.server)
	add := func(title string, restricted bool, pluginID string, lineup bool) {
		library, err := st.CreateLibrary(t.Context(), title, restricted, pluginID, "profile-default")
		if err != nil {
			t.Fatalf("CreateLibrary %s: %v", title, err)
		}
		f.ids[title] = library.ID
		if !lineup {
			return
		}
		sources := []livesource.Source{{Key: "k1", Number: "1", Title: title + " One", Locator: liveFixtureLocator}}
		if _, err := st.ReplaceLiveLineup(t.Context(), library.ID, sources, nil, livesource.RollingWindow(liveGraphNow)); err != nil {
			t.Fatalf("ReplaceLiveLineup %s: %v", title, err)
		}
	}
	add("Live", false, liveGraphPlugin, true)
	add("Restricted", true, liveGraphPlugin, true)
	add("Ungranted", false, liveGraphPlugin, true)
	add("Empty", false, liveGraphPlugin, false)
	add("Adult", false, liveAdultPlugin, true)
	add("Community", false, liveCommunityPlugin, true)
	add("Unserved", false, liveUnservedPlugin, true)
	add("Plain", false, livePlainPlugin, true)
	add("Missing", false, liveMissingPlugin, true)
	return f
}

// scope is a session scope granted every fixture Library except Ungranted.
func (f *liveLibrariesFixture) scope() auth.Scope {
	ids := make([]store.LibraryID, 0, len(f.ids))
	for title, id := range f.ids {
		if title != "Ungranted" {
			ids = append(ids, id)
		}
	}
	return auth.Scope{ProfileID: "profile-default", LibraryIDs: ids}
}

func (f *liveLibrariesFixture) titles(t *testing.T, scope auth.Scope) []string {
	t.Helper()
	infos, err := f.h.liveLibraries(t.Context(), scope)
	if err != nil {
		t.Fatalf("liveLibraries: %v", err)
	}
	if infos == nil {
		t.Fatal("liveLibraries = nil, want an empty list on the wire")
	}
	titles := make([]string, 0, len(infos))
	for _, info := range infos {
		if info.ID != string(f.ids[info.Title]) {
			t.Fatalf("liveLibraries entry %+v does not match the fixture Library", info)
		}
		titles = append(titles, info.Title)
	}
	slices.Sort(titles)
	return titles
}

// TestLiveLibrariesListsOnlyUsableLibraries is CORE-4128: only a visible,
// granted Library backed by an active, served live-source bundle with a
// visible Live Source is listed. Hidden and ungranted Libraries are never
// even probed against the tune path.
func TestLiveLibrariesListsOnlyUsableLibraries(t *testing.T) {
	t.Parallel()
	// feature:live-source-seam
	f := newLiveLibrariesFixture(t)
	want := []string{"Adult", "Community", "Live"}
	if isAppStoreBuild {
		// An App Store binary applies the store scope to every session.
		want = []string{"Live"}
	}
	if got := f.titles(t, f.scope()); !slices.Equal(got, want) {
		t.Fatalf("liveLibraries = %v, want %v (App Store build %v)", got, want, isAppStoreBuild)
	}
	for _, title := range []string{"Restricted", "Ungranted"} {
		if f.server.wasAsked(f.ids[title]) {
			t.Fatalf("tune path was asked about hidden Library %s", title)
		}
	}

	revealed := f.scope()
	revealed.Revealed = true
	if got := f.titles(t, revealed); !slices.Contains(got, "Restricted") || slices.Contains(got, "Ungranted") {
		t.Fatalf("revealed liveLibraries = %v, want Restricted and never Ungranted", got)
	}
}

// TestLiveLibrariesNeverListsAnotherProfilesLibrary is CORE-4128: a live
// Library granted only to another Profile never appears in a session's
// projection, even when that session is revealed, and is never probed against
// the tune path. Each scope is derived from the Profile's stored grants, the
// way a session of that Profile resolves it.
func TestLiveLibrariesNeverListsAnotherProfilesLibrary(t *testing.T) {
	t.Parallel()
	// feature:live-source-seam
	f := newLiveLibrariesFixture(t)
	other, err := f.st.CreateProfile(t.Context(), "Other", store.ProfileAdult, store.LibraryFilter{})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	theirs, err := f.st.CreateLibrary(t.Context(), "Theirs", false, liveGraphPlugin, other.ID)
	if err != nil {
		t.Fatalf("CreateLibrary Theirs: %v", err)
	}
	f.ids["Theirs"] = theirs.ID
	sources := []livesource.Source{{Key: "k1", Number: "1", Title: "Theirs One", Locator: liveFixtureLocator}}
	if _, err := f.st.ReplaceLiveLineup(t.Context(), theirs.ID, sources, nil, livesource.RollingWindow(liveGraphNow)); err != nil {
		t.Fatalf("ReplaceLiveLineup Theirs: %v", err)
	}
	profileScope := func(id store.ProfileID) auth.Scope {
		profile, err := f.st.Profile(t.Context(), id)
		if err != nil {
			t.Fatalf("Profile %s: %v", id, err)
		}
		return auth.Scope{ProfileID: profile.ID, Profile: profile.Kind, LibraryIDs: profile.Library}
	}

	mine := profileScope("profile-default")
	revealed := mine
	revealed.Revealed = true
	for name, scope := range map[string]auth.Scope{"default": mine, "revealed": revealed} {
		if got := f.titles(t, scope); slices.Contains(got, "Theirs") || !slices.Contains(got, "Live") {
			t.Fatalf("%s liveLibraries = %v, want Live and never another Profile's Library", name, got)
		}
	}
	if f.server.wasAsked(theirs.ID) {
		t.Fatal("tune path was asked about another Profile's Library")
	}

	// The other Profile sees its own Library and none of profile-default's.
	if got := f.titles(t, profileScope(other.ID)); !slices.Equal(got, []string{"Theirs"}) {
		t.Fatalf("other Profile liveLibraries = %v, want [Theirs]", got)
	}
}

// TestLiveLibrariesHonoursCertification drops a Library whose every Live
// Source the session's ceiling hides, and keeps one whose sources are only
// locked, since the surface shows a locked source.
func TestLiveLibrariesHonoursCertification(t *testing.T) {
	t.Parallel()
	// feature:live-source-seam
	f := newLiveLibrariesFixture(t)
	hidden := f.scope()
	hidden.Certification = []store.CertificationConstraint{{PluginID: liveGraphPlugin, Allowed: []string{"TV-G"}}}
	if got := f.titles(t, hidden); slices.Contains(got, "Live") {
		t.Fatalf("liveLibraries under a hiding ceiling = %v, want Live dropped", got)
	}
	locked := f.scope()
	locked.Certification = []store.CertificationConstraint{{PluginID: liveGraphPlugin, Allowed: []string{"TV-G"}, Locked: true}}
	if got := f.titles(t, locked); !slices.Contains(got, "Live") {
		t.Fatalf("liveLibraries under a locking ceiling = %v, want Live kept", got)
	}
}

// TestLiveLibrariesStoreScopeAdmitsOnlyPolicyProviders keeps an App
// Store-distribution session to official first-party bundles with no or the
// acquisition-adjacent sensitivity: an adult-sensitive or third-party live
// bundle never reaches a store client.
func TestLiveLibrariesStoreScopeAdmitsOnlyPolicyProviders(t *testing.T) {
	t.Parallel()
	// feature:live-source-seam
	f := newLiveLibrariesFixture(t)
	storeScope := f.scope()
	storeScope.DistributionClass = store.DeviceDistributionAppStore
	if got, want := f.titles(t, storeScope), []string{"Live"}; !slices.Equal(got, want) {
		t.Fatalf("app-store liveLibraries = %v, want %v", got, want)
	}
	if f.h.liveLibraryStoreAdmitted(liveMissingPlugin) {
		t.Fatal("an unknown plugin was admitted to the store scope")
	}
}

// TestLiveLibrariesFailsClosed covers suppression, an unwired tune path and a
// tune-path error: each lists nothing rather than guessing.
func TestLiveLibrariesFailsClosed(t *testing.T) {
	t.Parallel()
	// feature:live-source-seam
	t.Run("suppressed plugin", func(t *testing.T) {
		f := newLiveLibrariesFixture(t)
		f.h.suppressedPlugins = map[plugin.ID]bool{liveGraphPlugin: true}
		if got := f.titles(t, f.scope()); slices.Contains(got, "Live") {
			t.Fatalf("liveLibraries = %v, want the suppressed plugin's Library dropped", got)
		}
	})
	t.Run("unwired", func(t *testing.T) {
		f := newLiveLibrariesFixture(t)
		f.h.SetLiveLibraryServer(nil)
		if got := f.titles(t, f.scope()); len(got) != 0 {
			t.Fatalf("unwired liveLibraries = %v, want none", got)
		}
	})
	t.Run("tune path error", func(t *testing.T) {
		f := newLiveLibrariesFixture(t)
		f.server.err = errors.New("provider lookup failed")
		if infos, err := f.h.liveLibraries(t.Context(), f.scope()); err == nil {
			t.Fatalf("liveLibraries = %+v, want the error", infos)
		}
	})
}

// TestLiveLibrariesGraphIsSessionOnlyAndProviderNeutral reads the field over
// HTTP: a viewer gets ID and title only, with no plugin, provider or locator
// text anywhere in the body, and an unauthenticated request is refused.
func TestLiveLibrariesGraphIsSessionOnlyAndProviderNeutral(t *testing.T) {
	t.Parallel()
	// feature:live-source-seam
	f := newLiveLibrariesFixture(t)
	const query = `{"query":"{ liveLibraries { id title } }"}`
	post := func(authorize func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader([]byte(query)))
		if authorize != nil {
			authorize(req)
		}
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, req)
		return rec
	}
	rec := post(authorizeViewer)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"liveLibraries"`) || !strings.Contains(body, string(f.ids["Live"])) {
		t.Fatalf("viewer liveLibraries = %d %s, want the Live Library", rec.Code, body)
	}
	for _, leak := range []string{liveGraphPlugin, liveAdultPlugin, liveCommunityPlugin, "pluginID", "plugin", "locator", liveFixtureLocator, "tuner-secret", string(f.ids["Restricted"]), string(f.ids["Empty"])} {
		if strings.Contains(body, leak) {
			t.Fatalf("viewer liveLibraries leaked %q: %s", leak, body)
		}
	}

	anonymous := post(nil)
	if anonymous.Code == http.StatusOK && !strings.Contains(anonymous.Body.String(), `"errors"`) {
		t.Fatalf("unauthenticated liveLibraries = %d %s, want a refusal", anonymous.Code, anonymous.Body.String())
	}
	if strings.Contains(anonymous.Body.String(), string(f.ids["Live"])) {
		t.Fatalf("unauthenticated liveLibraries disclosed a Library: %s", anonymous.Body.String())
	}
}
