package graph

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

const (
	hideAlpha    = `{"query":"mutation H($mediaID: String!, $hidden: Boolean!){ setMediaHidden(mediaID:$mediaID, hidden:$hidden){ id hidden } }","variables":{"mediaID":"media-alpha","hidden":true}}`
	unhideAlpha  = `{"query":"mutation H($mediaID: String!, $hidden: Boolean!){ setMediaHidden(mediaID:$mediaID, hidden:$hidden){ id hidden } }","variables":{"mediaID":"media-alpha","hidden":false}}`
	readAlpha    = `{"query":"query M($id: String!){ media(id:$id){ id hidden } }","variables":{"id":"media-alpha"}}`
	hiddenSource = `{"query":"query { sourceItems(kind:\"hidden\"){ id } }"}`
)

func mediaHiddenFlag(t *testing.T, h *Handler, body string, authorize func(*http.Request)) (bool, bool) {
	t.Helper()
	data, errs := post(t, h, body, authorize)
	if len(errs) != 0 {
		return false, false
	}
	var info MediaInfo
	for _, raw := range data {
		if err := json.Unmarshal(raw, &info); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
	}
	return info.Hidden, info.ID == "media-alpha"
}

// TestSetMediaHiddenIsOwnerRevealedOnly pins CORE-3804 at the graph seam: only
// the owner's revealed session can hide a photo or see it once hidden; the
// owner's unrevealed session and every other Profile get "unknown media".
func TestSetMediaHiddenIsOwnerRevealedOnly(t *testing.T) {
	h := newTestHandlerWithStore(storetest.Open(t))
	if _, ok := mediaHiddenFlag(t, h, readAlpha, authorizeManagedProfile); !ok {
		t.Fatal("other Profile cannot read media-alpha before hiding; the leak check would be vacuous")
	}
	if _, ok := mediaHiddenFlag(t, h, hideAlpha, authorizeViewer); ok {
		t.Fatal("unrevealed session hid media-alpha")
	}
	if _, ok := mediaHiddenFlag(t, h, hideAlpha, authorizeManagedProfile); ok {
		t.Fatal("other Profile hid media-alpha")
	}
	if hidden, ok := mediaHiddenFlag(t, h, hideAlpha, authorizeRevealed); !ok || !hidden {
		t.Fatalf("revealed owner hide = (%v, %v), want hidden", hidden, ok)
	}
	if hidden, ok := mediaHiddenFlag(t, h, readAlpha, authorizeRevealed); !ok || !hidden {
		t.Fatalf("revealed owner read = (%v, %v), want hidden", hidden, ok)
	}
	for name, authorize := range map[string]func(*http.Request){
		"owner unrevealed": authorizeViewer,
		"other Profile":    authorizeManagedProfile,
	} {
		if _, ok := mediaHiddenFlag(t, h, readAlpha, authorize); ok {
			t.Fatalf("%s read a Hidden photo", name)
		}
		if _, ok := mediaHiddenFlag(t, h, unhideAlpha, authorize); ok {
			t.Fatalf("%s unhid a Hidden photo", name)
		}
		data, errs := post(t, h, hiddenSource, authorize)
		if len(errs) == 0 && json.Valid(data["sourceItems"]) && string(data["sourceItems"]) != `[]` {
			t.Fatalf("%s hidden Source = %s, want empty", name, data["sourceItems"])
		}
	}
	data, errs := post(t, h, hiddenSource, authorizeRevealed)
	if len(errs) != 0 || !strings.Contains(string(data["sourceItems"]), "media-alpha") {
		t.Fatalf("revealed owner hidden Source = %s errs=%v, want media-alpha", data["sourceItems"], errs)
	}
	if hidden, ok := mediaHiddenFlag(t, h, unhideAlpha, authorizeRevealed); !ok || hidden {
		t.Fatalf("revealed owner unhide = (%v, %v), want visible", hidden, ok)
	}
	if _, ok := mediaHiddenFlag(t, h, readAlpha, authorizeManagedProfile); !ok {
		t.Fatal("other Profile cannot read media-alpha after unhide")
	}
}
