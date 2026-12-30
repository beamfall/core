package graph

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestHomeFocusGraphRoundTrip(t *testing.T) {
	t.Parallel()
	handler := newTestHandlerWithStore(storetest.Open(t))
	const save = `mutation Save($modes: [HomeFocusModeInput!]!, $windows: [HomeFocusWindowInput!]!) {
		saveHomeFocus(modes: $modes, windows: $windows) {
			modes {id name destination sectionOrder hiddenSectionIDs} windows {modeID days start end}
		}
	}`
	result := postHomeStudioJSON(t, handler, save, map[string]any{
		"modes": []any{map[string]any{"id": "evening", "name": "Evening", "destination": "watch",
			"sectionOrder": []string{"recent"}, "hiddenSectionIDs": []string{"continue"}}},
		"windows": []any{map[string]any{"modeID": "evening", "days": []int{3}, "start": 19 * 60, "end": 20 * 60}},
	})
	if result["errors"] != nil {
		t.Fatalf("saveHomeFocus: %+v", result)
	}
	result = postHomeStudioJSON(t, handler, `query { homeFocus { modes { id sectionOrder hiddenSectionIDs } windows { modeID } listeningOrder watchingOrder } }`, nil)
	if result["errors"] != nil || len(result["data"].(map[string]any)["homeFocus"].(map[string]any)["modes"].([]any)) != 1 {
		t.Fatalf("homeFocus: %+v", result)
	}
	const query = `query Home($zone: String) { homeLayout(timeZone: $zone) {
		sections { id hidden } focus { activeMode { id name destination } nextChangeAt manual }
	} }`
	reply := postViewerHomeLayout(t, handler, query, map[string]any{"zone": "America/Toronto"})
	layout := reply.Data["homeLayout"]
	if len(reply.Errors) != 0 || layout.Focus == nil || layout.Focus.ActiveMode == nil ||
		layout.Focus.ActiveMode.ID != "evening" || layout.Focus.NextChangeAt == nil ||
		!layout.Focus.NextChangeAt.Equal(time.Unix(3600, 0)) || layout.Sections[0].ID != "recent" {
		t.Fatalf("Toronto Home = %+v errors %+v", layout, reply.Errors)
	}
	reply = postViewerHomeLayout(t, handler, query, map[string]any{"zone": "UTC"})
	if len(reply.Errors) != 0 || reply.Data["homeLayout"].Focus == nil || reply.Data["homeLayout"].Focus.ActiveMode != nil {
		t.Fatalf("UTC Home = %+v", reply)
	}
	reply = postViewerHomeLayout(t, handler, query, map[string]any{"zone": "bad/zone"})
	if len(reply.Errors) != 1 {
		t.Fatalf("invalid zone errors = %+v", reply.Errors)
	}
	result = postHomeStudioJSON(t, handler, `query {
		navigationManifest(timeZone:"America/Toronto") { layouts { id focus { activeMode { id } } } }
	}`, nil)
	if result["errors"] != nil {
		t.Fatalf("manifest: %+v", result)
	}
	found := false
	for _, raw := range result["data"].(map[string]any)["navigationManifest"].(map[string]any)["layouts"].([]any) {
		layout := raw.(map[string]any)
		if layout["id"] == "layout-home" {
			focus, _ := layout["focus"].(map[string]any)
			active, _ := focus["activeMode"].(map[string]any)
			found = active["id"] == "evening"
		}
	}
	if !found {
		t.Fatalf("manifest missed the scheduled mode: %+v", result)
	}
	for _, modeID := range []string{"evening", ""} {
		manual := modeID != ""
		result = postHomeStudioJSON(t, handler, `mutation Switch($mode: String!) {
			switchHomeFocus(modeID: $mode, timeZone: "UTC") { manual activeMode { id } }
		}`, map[string]any{"mode": modeID})
		if result["errors"] != nil || result["data"].(map[string]any)["switchHomeFocus"].(map[string]any)["manual"] != manual {
			t.Fatalf("switchHomeFocus(%q): %+v", modeID, result)
		}
	}
	result = postHomeStudioJSON(t, handler, save, map[string]any{"modes": []any{}, "windows": []any{}})
	if result["errors"] != nil {
		t.Fatalf("delete mode and schedule: %+v", result)
	}
	reply = postViewerHomeLayout(t, handler, query, nil)
	if len(reply.Errors) != 0 || reply.Data["homeLayout"].Focus != nil {
		t.Fatalf("focus remained after delete: %+v", reply)
	}
}

func TestHomeFocusLibrarySourceIsScoped(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	const query = `query FocusShelf($id: String!) { sourceItems(kind: "focus-library", value: $id) { id } }`
	assertCount := func(id string, hasItems bool) {
		t.Helper()
		result := postHomeStudioJSON(t, handler, query, map[string]any{"id": id})
		if result["errors"] != nil || (len(result["data"].(map[string]any)["sourceItems"].([]any)) > 0) != hasItems {
			t.Fatalf("focus-library %q: %+v", id, result)
		}
	}
	assertCount("library-local", true)
	assertCount("library-archive", false)
	assertCount("", false)
	if err := st.SetLibraryShowOnHome(context.Background(), "library-local", false); err != nil {
		t.Fatal(err)
	}
	assertCount("library-local", false)
}

func TestHomeMediaViewFiltersHomeSearchAndSeeAll(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	browse := []plugin.LayoutSpec{{ID: "browse", Role: "browse"}}
	registry, err := newTestPluginRegistry([]plugin.Bundle{
		{ID: "amber", DisplayName: plugin.L("Amber"), MediaLabel: plugin.L("Entry"), MediaClasses: []string{"audio"}, Layouts: browse},
		{ID: "violet", DisplayName: plugin.L("Violet"), MediaLabel: plugin.L("Entry"), MediaClasses: []string{"video"}, Layouts: browse},
		{ID: "jade", DisplayName: plugin.L("Jade"), MediaLabel: plugin.L("Entry"), MediaClasses: []string{"audio", "video"}, Layouts: browse},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(manifest.NewService(st, time.Now, registry), auth.NewService(st), st, registry)
	post := func(t *testing.T, query string, vars map[string]any) map[string]any {
		t.Helper()
		reply := postHomeStudioJSON(t, h, query, vars)
		if reply["errors"] != nil {
			t.Fatalf("GraphQL errors for %s: %+v", query, reply["errors"])
		}
		return reply["data"].(map[string]any)
	}
	libraries := map[string]store.LibraryID{}
	items := map[string][]string{}
	for _, name := range []string{"amber", "violet", "jade"} {
		library, err := st.CreateLibrary(ctx, name, false, name, "profile-default")
		if err != nil {
			t.Fatal(err)
		}
		libraries[name] = library.ID
		for i := range 2 {
			filename := fmt.Sprintf("%s-%d", name, i)
			// Each file has the same class. The Library bundle supplies the view class.
			item, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
				LibraryID: library.ID, Path: "/view/" + filename + ".mp4", Title: "Quartz " + filename,
				Container: "mp4", Codec: "h264", Class: store.MediaClassVideo, ContentFingerprint: filename,
			})
			if err != nil {
				t.Fatal(err)
			}
			items[name] = append(items[name], string(item.ID))
		}
	}
	post(t, `mutation { saveHomeFocus(modes: [{ id: "custom", name: "Custom" }], windows: []) { modes { id } } }`, nil)
	post(t, `mutation { switchHomeFocus(modeID: "custom") { manual } }`, nil)
	ids := func(raw any) []string {
		rows := raw.([]any)
		result := make([]string, 0, len(rows))
		for _, row := range rows {
			result = append(result, row.(map[string]any)["id"].(string))
		}
		return result
	}
	for _, tc := range []struct {
		view string
		hide string
	}{
		{view: "listen", hide: "violet"},
		{view: "watch", hide: "amber"},
		{view: "all"},
	} {
		t.Run(tc.view, func(t *testing.T) {
			data := post(t, `mutation Select($view: String!) { setHomeMediaView(view: $view, timeZone: "UTC") { mediaView } }`, map[string]any{"view": tc.view})
			if data["setHomeMediaView"].(map[string]any)["mediaView"] != tc.view {
				t.Fatalf("selection: %+v", data)
			}
			data = post(t, `query { navigationManifest(timeZone: "UTC") { layouts { id sections { id } focus { mediaView } } } }`, nil)
			var sections []string
			for _, raw := range data["navigationManifest"].(map[string]any)["layouts"].([]any) {
				layout := raw.(map[string]any)
				if layout["id"] == manifest.HomeLayoutID {
					sections = ids(layout["sections"])
				}
			}
			var want []string
			for name, library := range libraries {
				visible := name != tc.hide
				if slices.Contains(sections, "focus-recent-"+string(library)) != visible {
					t.Errorf("Library %q visibility in %v, want %v", name, sections, visible)
				}
				if visible {
					want = append(want, items[name]...)
				}
			}
			for _, query := range []string{
				`query Page($offset: Int) { searchResult(query: "Quartz", limit: 1, offset: $offset, timeZone: "UTC") { hasMore items { id } } }`,
				`query Page($offset: Int) { sourceItems(kind: "all-items", query: "Quartz", homeFocus: true, limit: 1, offset: $offset, timeZone: "UTC") { id } }`,
				`query Page($offset: Int) { sourceItems(kind: "all-items", query: "Quartz", home: true, limit: 1, offset: $offset, timeZone: "UTC") { id } }`,
			} {
				var got []string
				for i := 0; i <= len(want); i++ {
					data := post(t, query, map[string]any{"offset": i})
					rows := data["sourceItems"]
					if search, ok := data["searchResult"].(map[string]any); ok {
						rows = search["items"]
						if search["hasMore"] != (i+1 < len(want)) {
							t.Fatalf("search offset %d: %+v", i, search)
						}
					}
					got = append(got, ids(rows)...)
				}
				if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
					t.Errorf("filtered pages %v, want %v (%s)", got, want, query)
				}
			}
		})
	}
}
