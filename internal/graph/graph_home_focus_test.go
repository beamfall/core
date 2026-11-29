package graph

import (
	"context"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store/storetest"
)

func TestHomeFocusGraphRoundTrip(t *testing.T) {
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
