package graph

import (
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

func TestCircleBindingPreferenceBatch(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	save := func(value string) string {
		rec := postGraphQL(t, handler, authorizeViewer,
			`mutation S($key:String!,$value:String!){setClientPref(key:$key,value:$value){key}}`,
			map[string]any{"key": "circles-library-v1", "value": value})
		return rec.Body.String()
	}
	const batch = `{"expected":{},"changes":{"circles.library.v1.first":"one","circles.library.v1.second":"two"}}`
	if body := save(batch); !strings.Contains(body, `"key":"circles-library-v1"`) {
		t.Fatalf("batch save: %s", body)
	}
	if body := save(batch); !strings.Contains(body, "circle_bindings_changed") {
		t.Fatalf("stale save: %s", body)
	}
	prefs, err := st.ClientPrefs(t.Context(), "profile-default")
	if err != nil || len(prefs) != 3 || prefs[1].Key != "circles.library.v1.initialized" || prefs[1].Value != "1" {
		t.Fatalf("preferences: %v, %v", prefs, err)
	}
	other, err := st.ClientPrefs(t.Context(), "profile-managed")
	if err != nil || len(other) != 0 {
		t.Fatalf("other profile: %v, %v", other, err)
	}
}
