package graph

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type privateCollectionInfo struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Private      bool   `json:"private"`
	CoverMediaID string `json:"coverMediaID"`
	MemberCount  int    `json:"memberCount"`
	Members      []struct {
		MediaID string `json:"mediaID"`
	} `json:"members"`
}

func decodePrivateCollection(t *testing.T, raw json.RawMessage) privateCollectionInfo {
	t.Helper()
	var info privateCollectionInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatalf("decode collection: %v (%s)", err, raw)
	}
	return info
}

func wantCollectionError(t *testing.T, label string, errs []graphError, want string) {
	t.Helper()
	if len(errs) == 0 || !strings.Contains(errs[0].Message, want) {
		t.Fatalf("%s errors = %#v, want %q", label, errs, want)
	}
}

// TestPrivateCollectionOwnerEditsOnViewerDevice proves a Profile manages its
// own private Collection from a non-manager Device, that a household
// Collection still needs a manager Device, and that the cover follows the
// member visibility rules (CORE-2992).
func TestPrivateCollectionOwnerEditsOnViewerDevice(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	extra, _, err := st.ImportMediaFile(t.Context(), store.ImportMediaFile{
		LibraryID:          "library-local",
		Path:               "/library/cover.mp4",
		Title:              "Cover",
		Container:          "mp4",
		Codec:              "h264",
		Class:              store.MediaClassVideo,
		ContentFingerprint: "fingerprint-cover",
	})
	if err != nil {
		t.Fatalf("seed cover media: %v", err)
	}
	coverID := string(extra.ID)

	household := `{"query":"mutation { createCollection { id } }","variables":{"libraryID":"library-local","name":"Shared"}}`
	_, errs := post(t, handler, household, authorizeViewer)
	wantCollectionError(t, "household create on viewer device", errs, "manager role required")

	create := `{"query":"mutation C($private:Boolean){ createCollection(private:$private){ id private } }","variables":{"libraryID":"library-local","name":"Trip","private":true}}`
	data, errs := post(t, handler, create, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("private create errors = %#v", errs)
	}
	created := decodePrivateCollection(t, data["createCollection"])
	if !created.Private {
		t.Fatalf("created = %#v, want private", created)
	}

	add := `{"query":"mutation A($id:String!,$mediaIDs:[String!]!){ addCollectionMedia(collectionID:$id,mediaIDs:$mediaIDs){ memberCount } }","variables":{"id":"` + created.ID + `","mediaIDs":["media-alpha","` + coverID + `"]}}`
	if _, errs = post(t, handler, add, authorizeViewer); len(errs) != 0 {
		t.Fatalf("add errors = %#v", errs)
	}

	setCover := `{"query":"mutation U($id:String!,$coverMediaID:String){ updateCollection(id:$id,coverMediaID:$coverMediaID){ name coverMediaID } }","variables":{"id":"` + created.ID + `","coverMediaID":"` + coverID + `"}}`
	data, errs = post(t, handler, setCover, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("set cover errors = %#v", errs)
	}
	if got := decodePrivateCollection(t, data["updateCollection"]); got.CoverMediaID != coverID || got.Name != "Trip" {
		t.Fatalf("after set cover = %#v", got)
	}

	nonMember := `{"query":"mutation U($id:String!,$coverMediaID:String){ updateCollection(id:$id,coverMediaID:$coverMediaID){ coverMediaID } }","variables":{"id":"` + created.ID + `","coverMediaID":"media-missing"}}`
	if _, errs = post(t, handler, nonMember, authorizeViewer); len(errs) == 0 {
		t.Fatal("non-member cover was accepted")
	}

	// A trashed member is no longer visible: it leaves the member list and
	// stops being reported as the cover.
	if err := st.TrashMedia(t.Context(), extra.ID, store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatalf("trash cover media: %v", err)
	}
	list := `{"query":"query L($libraryID:String!){ collections(libraryID:$libraryID){ id private coverMediaID memberCount members { mediaID } } }","variables":{"libraryID":"library-local"}}`
	data, errs = post(t, handler, list, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("list errors = %#v", errs)
	}
	var listed []privateCollectionInfo
	if err := json.Unmarshal(data["collections"], &listed); err != nil {
		t.Fatalf("decode collections: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != created.ID || !listed[0].Private {
		t.Fatalf("owner list = %#v", listed)
	}
	if listed[0].CoverMediaID != "" || listed[0].MemberCount != 1 || listed[0].Members[0].MediaID != "media-alpha" {
		t.Fatalf("owner list after trashing cover = %#v", listed[0])
	}

	clearCover := `{"query":"mutation U($id:String!,$coverMediaID:String){ updateCollection(id:$id,coverMediaID:$coverMediaID){ coverMediaID } }","variables":{"id":"` + created.ID + `","coverMediaID":""}}`
	if _, errs = post(t, handler, clearCover, authorizeViewer); len(errs) != 0 {
		t.Fatalf("clear cover errors = %#v", errs)
	}

	del := `{"query":"mutation D($id:String!){ deleteCollection(id:$id){ id } }","variables":{"id":"` + created.ID + `"}}`
	if _, errs = post(t, handler, del, authorizeViewer); len(errs) != 0 {
		t.Fatalf("owner delete errors = %#v", errs)
	}
	restore := `{"query":"mutation R($id:String!){ restoreCollection(id:$id){ id } }","variables":{"id":"` + created.ID + `"}}`
	if _, errs = post(t, handler, restore, authorizeViewer); len(errs) != 0 {
		t.Fatalf("owner restore errors = %#v", errs)
	}
}

// TestPrivateCollectionInvisibleToOtherProfiles proves another Profile cannot
// list, read or edit a private Collection, and
// every refusal reads exactly like a Collection that does not exist.
func TestPrivateCollectionInvisibleToOtherProfiles(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)

	create := `{"query":"mutation C($private:Boolean){ createCollection(private:$private){ id } }","variables":{"libraryID":"library-local","name":"Mine","private":true}}`
	data, errs := post(t, handler, create, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("private create errors = %#v", errs)
	}
	id := decodePrivateCollection(t, data["createCollection"]).ID
	add := `{"query":"mutation A($id:String!,$mediaIDs:[String!]!){ addCollectionMedia(collectionID:$id,mediaIDs:$mediaIDs){ memberCount } }","variables":{"id":"` + id + `","mediaIDs":["media-alpha"]}}`
	if _, errs = post(t, handler, add, authorizeViewer); len(errs) != 0 {
		t.Fatalf("owner add errors = %#v", errs)
	}

	list := `{"query":"query L($libraryID:String!,$includeTrashed:Boolean){ collections(libraryID:$libraryID,includeTrashed:$includeTrashed){ id } }","variables":{"libraryID":"library-local","includeTrashed":true}}`
	child := `{"query":"mutation C($parentID:String!,$private:Boolean){ createCollection(parentID:$parentID,private:$private){ id } }","variables":{"libraryID":"library-local","name":"Nested","private":true,"parentID":"` + id + `"}}`
	mutations := map[string]string{
		"update":  `{"query":"mutation U($id:String!,$name:String!){ updateCollection(id:$id,name:$name){ id } }","variables":{"id":"` + id + `","name":"Stolen"}}`,
		"delete":  `{"query":"mutation D($id:String!){ deleteCollection(id:$id){ id } }","variables":{"id":"` + id + `"}}`,
		"restore": `{"query":"mutation R($id:String!){ restoreCollection(id:$id){ id } }","variables":{"id":"` + id + `"}}`,
		"add":     add,
		"remove":  `{"query":"mutation RM($id:String!,$mediaIDs:[String!]!){ removeCollectionMedia(collectionID:$id,mediaIDs:$mediaIDs){ id } }","variables":{"id":"` + id + `","mediaIDs":["media-alpha"]}}`,
		"reorder": `{"query":"mutation RO($id:String!,$mediaIDs:[String!]!){ reorderCollectionMedia(collectionID:$id,mediaIDs:$mediaIDs){ id } }","variables":{"id":"` + id + `","mediaIDs":["media-alpha"]}}`,
	}
	// The owner sees it from any Device: session-manager is profile-default
	// on the manager Mac.
	data, errs = post(t, handler, list, authorizeManager)
	if len(errs) != 0 || !strings.Contains(string(data["collections"]), id) {
		t.Fatalf("owner on another device list = %s, %#v", data["collections"], errs)
	}

	for name, auth := range map[string]func(*http.Request){"managed": authorizeManaged} {
		data, errs = post(t, handler, list, auth)
		if len(errs) != 0 {
			t.Fatalf("%s list errors = %#v", name, errs)
		}
		if strings.Contains(string(data["collections"]), id) {
			t.Fatalf("%s listed another Profile's private collection: %s", name, data["collections"])
		}
		_, errs = post(t, handler, child, auth)
		wantCollectionError(t, name+" create child", errs, "unknown collection")
		for verb, body := range mutations {
			_, errs = post(t, handler, body, auth)
			wantCollectionError(t, name+" "+verb, errs, "unknown collection")
		}
	}

	// The owner's Collection is untouched by every refused attempt.
	got, err := st.VisibleCollection(t.Context(), store.CollectionID(id), true, store.LibraryFilter{AllLibraries: true, ViewerProfileID: "profile-default"})
	if err != nil || got.Name != "Mine" || got.TrashedAt != nil {
		t.Fatalf("owner collection after refused edits = %#v, %v", got, err)
	}
}
