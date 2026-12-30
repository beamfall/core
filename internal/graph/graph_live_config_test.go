//go:build !beamfall_appstore

package graph

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

const (
	liveTestPluginID   = "airwaves"
	plainTestPluginID  = "starlog"
	liveTestSecretWord = "tok-7f3a-very-secret" // #nosec G101 -- a test sentinel proving the value is never echoed
)

type fakeLiveSourceConfigs struct {
	saved      map[store.LibraryID]LiveSourceConfig
	setErr     error
	readErr    error
	setPlugins []string
}

func (f *fakeLiveSourceConfigs) SetLiveSourceConfig(_ context.Context, pluginID string, libraryID store.LibraryID, config LiveSourceConfig) error {
	if f.setErr != nil {
		return f.setErr
	}
	if f.saved == nil {
		f.saved = map[store.LibraryID]LiveSourceConfig{}
	}
	f.saved[libraryID] = config
	f.setPlugins = append(f.setPlugins, pluginID)
	return nil
}

func (f *fakeLiveSourceConfigs) LiveSourceConfigured(_ context.Context, _ string, libraryID store.LibraryID) (bool, error) {
	if f.readErr != nil {
		return false, f.readErr
	}
	_, ok := f.saved[libraryID]
	return ok, nil
}

func newLiveSourceTestHandler(t *testing.T, st *store.Store, configs LiveSourceConfigStore) *Handler {
	t.Helper()
	registry, err := newTestPluginRegistry([]plugin.Bundle{
		{
			ID:                 liveTestPluginID,
			Version:            "1.0.0",
			DisplayName:        plugin.L("Airwaves"),
			MediaLabel:         plugin.L("Channel"),
			MediaClasses:       []string{"video"},
			FeatureEligibility: []string{plugin.FeatureLiveSource},
			Layouts:            []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
		{
			ID:           plainTestPluginID,
			Version:      "1.0.0",
			DisplayName:  plugin.L("Starlog"),
			MediaLabel:   plugin.L("Track"),
			MediaClasses: []string{"audio"},
			Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, nil),
		auth.NewService(st),
		st,
		registry,
	)
	h.liveSourceConfigs = configs
	return h
}

const setLiveSourceMutation = `mutation S($libraryID: String!, $playlistURL: String!, $guideURL: String, $headers: [LiveSourceHeaderInput!], $groups: [String!]) {
  setLiveSourceConfig(libraryID: $libraryID, playlistURL: $playlistURL, guideURL: $guideURL, headers: $headers, groups: $groups) { libraryID configured }
}`

const liveSourceStatusQuery = `query Q($libraryID: String!) { liveSourceConfig(libraryID: $libraryID) { libraryID configured } }`

func liveSourceVars(libraryID store.LibraryID, playlistURL string, extra map[string]any) map[string]any {
	vars := map[string]any{"libraryID": string(libraryID), "playlistURL": playlistURL}
	for k, v := range extra {
		vars[k] = v
	}
	return vars
}

// TestSetLiveSourceConfigStoresAndNeverEchoes is CORE-3984: an Admin-Session
// manager stores a live Library's source, the values reach only the store
// seam, and the response, status read and errors never carry them.
func TestSetLiveSourceConfigStoresAndNeverEchoes(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	lib, err := st.CreateLibrary(ctx, "Live", false, liveTestPluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	configs := &fakeLiveSourceConfigs{}
	h := newLiveSourceTestHandler(t, st, configs)
	vars := liveSourceVars(lib.ID, "https://lineup.example/"+liveTestSecretWord+".m3u", map[string]any{
		"guideURL": "http://guide.example/guide.xml",
		"headers":  []map[string]string{{"name": "Authorization", "value": "Bearer " + liveTestSecretWord}, {"name": "", "value": ""}},
		"groups":   []string{" News ", "News", "Sports"},
	})

	// Without an open Admin Session the manager is refused and nothing is stored.
	refused := postGraphJSON(t, h, authorizeManager, setLiveSourceMutation, vars)
	if len(refused.Errors) == 0 || len(configs.saved) != 0 {
		t.Fatalf("non-admin setLiveSourceConfig = %+v, saved %d", refused.Errors, len(configs.saved))
	}
	viewer := postGraphJSON(t, h, authorizeViewer, setLiveSourceMutation, vars)
	if len(viewer.Errors) == 0 || len(configs.saved) != 0 {
		t.Fatalf("viewer setLiveSourceConfig = %+v", viewer.Errors)
	}

	openManagerAdminSession(t, st)
	resp := postGraphJSON(t, h, authorizeManager, setLiveSourceMutation, vars)
	if len(resp.Errors) != 0 {
		t.Fatalf("setLiveSourceConfig errors = %+v", resp.Errors)
	}
	if raw := string(resp.Data["setLiveSourceConfig"]); strings.Contains(raw, liveTestSecretWord) || !strings.Contains(raw, `"configured":true`) {
		t.Fatalf("setLiveSourceConfig response = %s", raw)
	}
	saved := configs.saved[lib.ID]
	if saved.PlaylistURL != "https://lineup.example/"+liveTestSecretWord+".m3u" || saved.GuideURL != "http://guide.example/guide.xml" {
		t.Fatalf("saved URLs = %+v", saved)
	}
	if len(saved.Headers) != 1 || saved.Headers[0] != (LiveSourceHeader{Name: "Authorization", Value: "Bearer " + liveTestSecretWord}) {
		t.Fatalf("saved headers = %+v", saved.Headers)
	}
	if strings.Join(saved.Groups, ",") != "News,Sports" {
		t.Fatalf("saved groups = %q", saved.Groups)
	}
	if configs.setPlugins[0] != liveTestPluginID {
		t.Fatalf("plugin = %q", configs.setPlugins[0])
	}
	for _, rendered := range []string{saved.String(), saved.GoString()} {
		if strings.Contains(rendered, liveTestSecretWord) {
			t.Fatalf("formatted config leaks a value: %s", rendered)
		}
	}

	var status LiveSourceConfigStatus
	execGraph(t, h, authorizeManager, liveSourceStatusQuery, map[string]any{"libraryID": string(lib.ID)}, "liveSourceConfig", &status)
	if !status.Configured || status.LibraryID != string(lib.ID) {
		t.Fatalf("status = %+v", status)
	}

	// A store failure is reported with a fixed message.
	configs.setErr = errors.New("open /data/secrets/" + liveTestSecretWord + ": permission denied")
	failed := postGraphJSON(t, h, authorizeManager, setLiveSourceMutation, vars)
	if len(failed.Errors) != 1 || failed.Errors[0].Message != "live source configuration could not be saved" {
		t.Fatalf("store failure = %+v", failed.Errors)
	}
}

func TestSetLiveSourceConfigValidation(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	live, err := st.CreateLibrary(ctx, "Live", false, liveTestPluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := st.CreateLibrary(ctx, "Tunes", false, plainTestPluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	configs := &fakeLiveSourceConfigs{}
	h := newLiveSourceTestHandler(t, st, configs)
	openManagerAdminSession(t, st)

	cases := []struct {
		name    string
		library store.LibraryID
		url     string
		extra   map[string]any
		want    string
	}{
		{"not live", plain.ID, "https://a.example/x.m3u", nil, "this library does not take a live source"},
		{"unknown library", "lib-missing", "https://a.example/x.m3u", nil, "unknown library"},
		{"empty playlist", live.ID, "  ", nil, "playlistURL is required"},
		{"file scheme", live.ID, "file:///etc/" + liveTestSecretWord, nil, "playlistURL must be"},
		{"userinfo", live.ID, "https://user:" + liveTestSecretWord + "@a.example/x.m3u", nil, "playlistURL must be"},
		{"no host", live.ID, "https:///x.m3u", nil, "playlistURL must be"},
		{"fragment", live.ID, "https://a.example/x.m3u#" + liveTestSecretWord, nil, "playlistURL must be"},
		{"credential query", live.ID, "https://a.example/x.m3u?apiKey=" + liveTestSecretWord, nil, "playlistURL must be"},
		{"token query", live.ID, "https://a.example/x.m3u?access_token=" + liveTestSecretWord, nil, "playlistURL must be"},
		{"joined token query", live.ID, "https://a.example/x.m3u?apitoken=" + liveTestSecretWord, nil, "playlistURL must be"},
		{"short password query", live.ID, "https://a.example/x.m3u?pwd=" + liveTestSecretWord, nil, "playlistURL must be"},
		{"control character value", live.ID, "https://a.example/x.m3u", map[string]any{"headers": []map[string]string{{"name": "X-Token", "value": liveTestSecretWord + "\x01"}}}, "headers has an empty, too long or multi-line value"},
		{"routing header", live.ID, "https://a.example/x.m3u", map[string]any{"headers": []map[string]string{{"name": "Host", "value": liveTestSecretWord}}}, "headers has an invalid header name"},
		{"proxy header", live.ID, "https://a.example/x.m3u", map[string]any{"headers": []map[string]string{{"name": "Proxy-Authorization", "value": liveTestSecretWord}}}, "headers has an invalid header name"},
		{"guide scheme", live.ID, "https://a.example/x.m3u", map[string]any{"guideURL": "ftp://g.example/" + liveTestSecretWord}, "guideURL must be"},
		{"bad header name", live.ID, "https://a.example/x.m3u", map[string]any{"headers": []map[string]string{{"name": "Bad Name", "value": liveTestSecretWord}}}, "headers has an invalid header name"},
		{"multiline header", live.ID, "https://a.example/x.m3u", map[string]any{"headers": []map[string]string{{"name": "X-Token", "value": liveTestSecretWord + "\r\nX-Evil: 1"}}}, "headers has an empty, too long or multi-line value"},
		{"empty header value", live.ID, "https://a.example/x.m3u", map[string]any{"headers": []map[string]string{{"name": "X-Token", "value": ""}}}, "headers has an empty"},
		{"duplicate header", live.ID, "https://a.example/x.m3u", map[string]any{"headers": []map[string]string{{"name": "X-Token", "value": "a"}, {"name": "x-token", "value": liveTestSecretWord}}}, "headers names a header more than once"},
		{"group line break", live.ID, "https://a.example/x.m3u", map[string]any{"groups": []string{"News\n" + liveTestSecretWord}}, "groups has an entry"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := postGraphJSON(t, h, authorizeManager, setLiveSourceMutation, liveSourceVars(tc.library, tc.url, tc.extra))
			if len(resp.Errors) != 1 || !strings.HasPrefix(resp.Errors[0].Message, tc.want) {
				t.Fatalf("errors = %+v, want prefix %q", resp.Errors, tc.want)
			}
			if strings.Contains(resp.Errors[0].Message, liveTestSecretWord) {
				t.Fatalf("error echoes a value: %q", resp.Errors[0].Message)
			}
		})
	}
	if len(configs.saved) != 0 {
		t.Fatalf("invalid input reached the store: %+v", configs.saved)
	}
}

func TestLiveSourceConfigUnavailableWithoutStore(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(context.Background(), "Live", false, liveTestPluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	h := newLiveSourceTestHandler(t, st, nil)
	openManagerAdminSession(t, st)
	resp := postGraphJSON(t, h, authorizeManager, setLiveSourceMutation, liveSourceVars(lib.ID, "https://a.example/x.m3u", nil))
	if len(resp.Errors) != 1 || resp.Errors[0].Message != "live source configuration is unavailable on this server" {
		t.Fatalf("errors = %+v", resp.Errors)
	}
}

// TestLiveSourceLibraryTakesNoRoots: a live-source Library is created without
// folders, and folders are refused on create and on later edits.
func TestLiveSourceLibraryTakesNoRoots(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newLiveSourceTestHandler(t, st, &fakeLiveSourceConfigs{})
	openManagerAdminSession(t, st)
	const create = `mutation C($title: String!, $pluginID: String, $roots: [String!]) { createLibrary(title: $title, pluginID: $pluginID, roots: $roots) { id } }`

	var created LibraryInfo
	execGraph(t, h, authorizeManager, create, map[string]any{"title": "Live", "pluginID": liveTestPluginID}, "createLibrary", &created)
	if created.ID == "" {
		t.Fatal("createLibrary returned no id")
	}
	roots, err := st.LibraryRoots(context.Background(), store.LibraryID(created.ID))
	if err != nil || len(roots) != 0 {
		t.Fatalf("roots = %v, %v", roots, err)
	}

	dir := t.TempDir()
	withRoots := postGraphJSON(t, h, authorizeManager, create, map[string]any{"title": "Live 2", "pluginID": liveTestPluginID, "roots": []string{dir}})
	if len(withRoots.Errors) != 1 || withRoots.Errors[0].Message != "a live source library has no folders" {
		t.Fatalf("create with roots = %+v", withRoots.Errors)
	}
	const setRoots = `mutation R($libraryID: String!, $roots: [String!]!) { setLibraryRoots(libraryID: $libraryID, roots: $roots) { id } }`
	edit := postGraphJSON(t, h, authorizeManager, setRoots, map[string]any{"libraryID": created.ID, "roots": []string{dir}})
	if len(edit.Errors) != 1 || edit.Errors[0].Message != "a live source library has no folders" {
		t.Fatalf("setLibraryRoots = %+v", edit.Errors)
	}
	// Clearing roots stays allowed.
	var cleared LibraryInfo
	execGraph(t, h, authorizeManager, setRoots, map[string]any{"libraryID": created.ID, "roots": []string{}}, "setLibraryRoots", &cleared)
}

func TestAgentTokensCannotReplaceALiveSource(t *testing.T) {
	t.Parallel()
	if !agentTokenDenied["setlivesourceconfig"] {
		t.Fatal("setLiveSourceConfig must stay Admin Session only: it overwrites credentials that cannot be read back")
	}
}
