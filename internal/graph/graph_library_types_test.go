package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

const (
	typesPlainPluginID     = "starlog"
	typesFeedPluginID      = "relay"
	typesSensitivePluginID = "nightowl"
	typesSecretWord        = "hush-41c9-setup-secret" // #nosec G101 -- a test sentinel proving the value is never echoed
)

func typesTestBundles() []plugin.Bundle {
	return []plugin.Bundle{
		{
			ID:           typesPlainPluginID,
			Version:      "1.0.0",
			DisplayName:  plugin.L("Starlog"),
			MediaLabel:   plugin.L("Track"),
			MediaClasses: []string{"audio"},
			Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
		{
			ID:           typesFeedPluginID,
			Version:      "1.0.0",
			DisplayName:  plugin.L("Relay"),
			MediaLabel:   plugin.L("Clip"),
			MediaClasses: []string{"audio"},
			Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
			LibraryTypes: []sdk.LibraryTypeSpec{{
				ID:          "relays",
				DisplayName: plugin.L("Relays"),
				Description: plugin.L("Follow relay feeds."),
				Icon:        "broadcast",
				Group:       "remote",
				Setup: sdk.LibrarySetupSpec{
					Kind:    sdk.LibrarySetupFeed,
					Folders: sdk.LibraryFolderRange{Min: 0, Max: 1},
					Fields: []sdk.LibrarySetupField{
						{Name: "feeds", Type: sdk.SetupFieldURLList, Label: plugin.L("Feed addresses")},
						{Name: "token", Type: sdk.SetupFieldSecret, Label: plugin.L("Token"), Advanced: true},
						{Name: "private", Type: sdk.SetupFieldURLList, Label: plugin.L("Private feeds"), Secret: true, Advanced: true},
					},
				},
			}},
		},
		{
			ID:               typesSensitivePluginID,
			Version:          "1.0.0",
			DisplayName:      plugin.L("Night Owl"),
			MediaLabel:       plugin.L("Clip"),
			MediaClasses:     []string{"video"},
			Layouts:          []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
			StoreSensitivity: "adult",
		},
	}
}

func newLibraryTypesTestHandler(t *testing.T, st *store.Store) *Handler {
	t.Helper()
	registry, err := newTestPluginRegistry(typesTestBundles())
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, nil),
		auth.NewService(st),
		st,
		registry,
	)
	h.feedCatalogue = newFakeSubscriptionCatalogue()
	return h
}

// addressProber fails the addresses it lists and reads every other one.
type addressProber struct {
	mu    sync.Mutex
	fail  map[string]bool
	calls []string
}

func (p *addressProber) ProbeFeed(_ context.Context, feedURL string) (FeedProbe, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, feedURL)
	if p.fail[feedURL] {
		return FeedProbe{}, errors.New("unreachable")
	}
	return FeedProbe{Title: "Show " + fmt.Sprint(len(p.calls)), EntryCount: 2, CatalogBytes: 1000}, nil
}

func countLibraries(t *testing.T, st *store.Store) int {
	t.Helper()
	libraries, err := st.Libraries(context.Background(), store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	return len(libraries)
}

const libraryTypesQuery = `{ libraryTypes { pluginID id displayName icon group setup { kind folders { min max } fields { name type secret default advanced } } } }`

func TestLibraryTypesListsDeclaredAndFallbackTypes(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	openManagerAdminSession(t, st)
	h := newLibraryTypesTestHandler(t, st)
	var types []LibraryTypeInfo
	execGraph(t, h, authorizeManager, libraryTypesQuery, nil, "libraryTypes", &types)
	byPlugin := map[string]LibraryTypeInfo{}
	for _, info := range types {
		byPlugin[info.PluginID] = info
	}
	plain, ok := byPlugin[typesPlainPluginID]
	if !ok || plain.ID != sdk.DefaultLibraryTypeID || plain.Setup.Kind != sdk.LibrarySetupFolder || plain.Setup.Folders.Min != 1 {
		t.Fatalf("fallback type = %+v (present %v)", plain, ok)
	}
	if plain.DisplayName["en"] != "Starlog" || len(plain.Setup.Fields) != 0 {
		t.Fatalf("fallback type = %+v", plain)
	}
	feed := byPlugin[typesFeedPluginID]
	if feed.ID != "relays" || feed.Setup.Kind != sdk.LibrarySetupFeed || feed.Setup.Folders.Max != 1 || len(feed.Setup.Fields) != 3 {
		t.Fatalf("declared type = %+v", feed)
	}
	if token := feed.Setup.Fields[1]; !token.Secret || token.Default != "" || !token.Advanced {
		t.Fatalf("secret field = %+v", token)
	}
	if _, ok := byPlugin[typesSensitivePluginID]; ok == isAppStoreBuild {
		t.Fatalf("sensitive plugin's type present = %v in an App Store build = %v", ok, isAppStoreBuild)
	}
}

func TestLibraryTypesOmitsSuppressedAndStoreSensitivePlugins(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newLibraryTypesTestHandler(t, st)
	h.SetSuppressedPlugins([]plugin.ID{typesFeedPluginID})
	for _, info := range h.libraryTypes(auth.Scope{}) {
		if info.PluginID == typesFeedPluginID {
			t.Fatalf("suppressed plugin offered %+v", info)
		}
	}
	for _, info := range h.libraryTypes(auth.Scope{DistributionClass: store.DeviceDistributionAppStore}) {
		if info.PluginID == typesSensitivePluginID {
			t.Fatalf("store surface offered a store-sensitive type %+v", info)
		}
	}
}

const createTypedLibrary = `mutation C($title: String!, $pluginID: String, $roots: [String!], $libraryType: String, $familyScope: String, $setup: [LibrarySetupValueInput!]) {
  createLibrary(title: $title, pluginID: $pluginID, roots: $roots, libraryType: $libraryType, familyScope: $familyScope, setup: $setup) { id roots setupRefused { field index code } }
}`

func TestCreateLibraryTypeRefusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		vars map[string]any
		want string
	}{
		{"unknown type", map[string]any{"pluginID": typesFeedPluginID, "libraryType": "nope"}, "unknown library type"},
		{"setup without type", map[string]any{"pluginID": typesFeedPluginID, "setup": []map[string]any{{"name": "feeds", "values": []string{"https://a.example/f.xml"}}}}, "setup requires a libraryType"},
		{"type without plugin", map[string]any{"libraryType": "relays"}, "libraryType requires a plugin-bound library"},
		{"bad shape", map[string]any{"pluginID": typesFeedPluginID, "libraryType": "relays", "setup": []any{"feeds"}}, "setup must be a list of {name, value, values, headers}"},
		{"invalid url", map[string]any{"pluginID": typesFeedPluginID, "libraryType": "relays", "roots": []string{"/media/a"}, "setup": []map[string]any{{"name": "feeds", "values": []string{"https://ok.example/f.xml", "ftp://" + typesSecretWord}}}}, "library setup refused: feeds[1]: invalid-url"},
		{"unknown field", map[string]any{"pluginID": typesFeedPluginID, "libraryType": "relays", "roots": []string{"/media/a"}, "setup": []map[string]any{{"name": typesSecretWord, "value": typesSecretWord}}}, "library setup refused: unknown[0]: unknown-field"},
		{"secret without consumer", map[string]any{"pluginID": typesFeedPluginID, "libraryType": "relays", "roots": []string{"/media/a"}, "setup": []map[string]any{{"name": "token", "value": typesSecretWord}}}, "library setup refused: token: rejected"},
		{"secret feed address", map[string]any{"pluginID": typesFeedPluginID, "libraryType": "relays", "roots": []string{"/media/a"}, "setup": []map[string]any{{"name": "private", "values": []string{"https://p.example/f.xml?k=" + typesSecretWord}}}}, "library setup refused: private: rejected"},
		{"feed without folder or media dir", map[string]any{"pluginID": typesFeedPluginID, "libraryType": "relays", "setup": []map[string]any{{"name": "feeds", "values": []string{"https://a.example/f.xml"}}}}, "library setup refused: folders: folders-min"},
		{"too many folders", map[string]any{"pluginID": typesFeedPluginID, "libraryType": "relays", "roots": []string{"/media/a", "/media/b"}}, "library setup refused: folders: folders-max"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := storetest.Open(t)
			openManagerAdminSession(t, st)
			h := newLibraryTypesTestHandler(t, st)
			before := countLibraries(t, st)
			vars := map[string]any{"title": "Typed"}
			for k, v := range tc.vars {
				vars[k] = v
			}
			body, resp := rawGraph(t, h, authorizeManager, createTypedLibrary, vars)
			if len(resp.Errors) == 0 || !strings.HasPrefix(resp.Errors[0].Message, tc.want) {
				t.Fatalf("errors = %+v, want %q", resp.Errors, tc.want)
			}
			if strings.Contains(body, typesSecretWord) {
				t.Fatalf("response echoed a setup value: %s", body)
			}
			if after := countLibraries(t, st); after != before {
				t.Fatalf("libraries = %d, want %d: a refused setup must create nothing", after, before)
			}
		})
	}
}

func TestCreateFeedLibraryGetsServerFolderAndReportsFailedFollows(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	openManagerAdminSession(t, st)
	h := newLibraryTypesTestHandler(t, st)
	mediaDir := filepath.Join(t.TempDir(), "library-media")
	h.SetLibraryMediaDir(mediaDir)
	bad := "https://down.example/feed.xml?k=" + typesSecretWord
	prober := &addressProber{fail: map[string]bool{bad: true}}
	h.SetFeedProber(prober)
	h.SetSubscriptionPoller(&recordingPoller{})
	h.SetFeedErrorClassifier(func(error) store.FeedErrorClass { return store.FeedErrorDNS })

	body, resp := rawGraph(t, h, authorizeManager, createTypedLibrary, map[string]any{
		"title":       "Shows",
		"pluginID":    typesFeedPluginID,
		"libraryType": "relays",
		"setup":       []map[string]any{{"name": "feeds", "values": []string{"https://up.example/a.xml", bad, "https://up.example/b.xml"}}},
	})
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %+v", resp.Errors)
	}
	if strings.Contains(body, typesSecretWord) {
		t.Fatalf("response echoed a feed address: %s", body)
	}
	var created struct {
		ID           string                    `json:"id"`
		Roots        []string                  `json:"roots"`
		SetupRefused []LibrarySetupRefusalInfo `json:"setupRefused"`
	}
	if err := json.Unmarshal(resp.Data["createLibrary"], &created); err != nil {
		t.Fatal(err)
	}
	wantRoot := filepath.Join(mediaDir, created.ID)
	if len(created.Roots) != 1 || created.Roots[0] != wantRoot {
		t.Fatalf("roots = %v, want [%s]", created.Roots, wantRoot)
	}
	info, err := os.Stat(wantRoot)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o750 {
		t.Fatalf("server folder = %v, %v", info, err)
	}
	if len(created.SetupRefused) != 1 || created.SetupRefused[0] != (LibrarySetupRefusalInfo{Field: "feeds", Index: 1, Code: sdk.SetupRefusalRejected}) {
		t.Fatalf("setupRefused = %+v", created.SetupRefused)
	}
	subscriptions, err := st.Subscriptions(context.Background(), store.LibraryID(created.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(subscriptions) != 2 {
		t.Fatalf("subscriptions = %d, want 2", len(subscriptions))
	}
}

func TestLibrarySetupPlanRedacts(t *testing.T) {
	t.Parallel()
	plan := &librarySetupPlan{
		liveSource: &LiveSourceConfig{PlaylistURL: "https://x.example/" + typesSecretWord},
		feeds:      []librarySetupFeed{{field: "feeds", url: "https://x.example/" + typesSecretWord}},
		applyInput: sdk.LibrarySetupInput{Values: []sdk.LibrarySetupValue{{Name: "feeds", Values: []string{"https://x.example/" + typesSecretWord}}}},
	}
	for _, rendered := range []string{fmt.Sprint(plan), fmt.Sprintf("%+v", plan), fmt.Sprintf("%#v", plan), plan.LogValue().String()} {
		if strings.Contains(rendered, typesSecretWord) {
			t.Fatalf("plan rendered a setup value: %s", rendered)
		}
	}
}

// A store-sensitive plugin is refused on a store surface even without a
// libraryType (CORE-4043).
func TestCreateLibraryRefusesStoreSensitivePluginWithoutTypeOnStoreSurface(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newLibraryTypesTestHandler(t, st)
	before := countLibraries(t, st)
	req := request{Variables: map[string]any{"title": "Night", "pluginID": string(typesSensitivePluginID)}}
	scope := auth.Scope{DistributionClass: store.DeviceDistributionAppStore}
	if _, err := h.createLibrary(context.Background(), scope, req); err == nil || !strings.Contains(err.Error(), "unknown plugin") {
		t.Fatalf("store surface create err = %v, want unknown plugin", err)
	}
	if countLibraries(t, st) != before {
		t.Fatal("a refused create must leave no Library behind")
	}
}
