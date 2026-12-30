package graph

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store/storetest"
)

type collectionShareListing struct {
	ID             string `json:"id"`
	Private        bool   `json:"private"`
	SharedWithMe   bool   `json:"sharedWithMe"`
	OwnerProfileID string `json:"ownerProfileID"`
}

// TestCollectionShareGraphACL proves CORE-2988 over the API: a Profile with
// no share cannot list the album, read its items or its share set; a grant
// makes it readable but never editable; a revoke hides it again on the very
// next request.
func TestCollectionShareGraphACL(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)

	create := `{"query":"mutation C($private:Boolean){ createCollection(private:$private){ id } }","variables":{"libraryID":"library-local","name":"Trip","private":true}}`
	data, errs := post(t, handler, create, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("create errors = %#v", errs)
	}
	id := decodePrivateCollection(t, data["createCollection"]).ID
	add := `{"query":"mutation A($id:String!,$mediaIDs:[String!]!){ addCollectionMedia(collectionID:$id,mediaIDs:$mediaIDs){ memberCount } }","variables":{"id":"` + id + `","mediaIDs":["media-alpha"]}}`
	if _, errs = post(t, handler, add, authorizeViewer); len(errs) != 0 {
		t.Fatalf("owner add errors = %#v", errs)
	}

	list := `{"query":"query L($libraryID:String!){ collections(libraryID:$libraryID){ id private sharedWithMe ownerProfileID } }","variables":{"libraryID":"library-local"}}`
	items := `{"query":"query S($v:String!){ sourceItems(kind:\"collection\", value:$v, limit:10){ id } }","variables":{"v":"` + id + `"}}`
	sharesQ := `{"query":"query Q($id:String!){ collectionShares(id:$id){ collectionID profileIDs ambient } }","variables":{"id":"` + id + `"}}`
	share := func(ids string, ambient bool) string {
		amb := "false"
		if ambient {
			amb = "true"
		}
		return `{"query":"mutation S($id:String!,$profileIDs:[String!],$ambient:Boolean){ setCollectionShares(id:$id,profileIDs:$profileIDs,ambient:$ambient){ collectionID profileIDs ambient } }","variables":{"id":"` + id + `","profileIDs":[` + ids + `],"ambient":` + amb + `}}`
	}
	listed := func() []collectionShareListing {
		t.Helper()
		data, errs := post(t, handler, list, authorizeManaged)
		if len(errs) != 0 {
			t.Fatalf("managed list errors = %#v", errs)
		}
		var out []collectionShareListing
		if err := json.Unmarshal(data["collections"], &out); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		var mine []collectionShareListing
		for _, c := range out {
			if c.ID == id {
				mine = append(mine, c)
			}
		}
		return mine
	}
	assertHidden := func(label string) {
		t.Helper()
		if got := listed(); len(got) != 0 {
			t.Fatalf("%s: managed lists the album: %#v", label, got)
		}
		data, errs := post(t, handler, items, authorizeManaged)
		if len(errs) == 0 && strings.Contains(string(data["sourceItems"]), "media-alpha") {
			t.Fatalf("%s: managed reads the album items: %s", label, data["sourceItems"])
		}
		_, errs = post(t, handler, sharesQ, authorizeManaged)
		wantCollectionError(t, label+" shares read", errs, "unknown collection")
		_, errs = post(t, handler, share(`"profile-managed"`, true), authorizeManaged)
		wantCollectionError(t, label+" self-grant", errs, "unknown collection")
	}

	assertHidden("before grant")

	// Owner-only validation.
	_, errs = post(t, handler, share(`"profile-nobody"`, false), authorizeViewer)
	wantCollectionError(t, "unknown grantee", errs, "unknown profile")
	_, errs = post(t, handler, share(`"profile-default"`, false), authorizeViewer)
	wantCollectionError(t, "owner grantee", errs, "cannot be shared with its owner")

	data, errs = post(t, handler, share(`"profile-managed"`, false), authorizeViewer)
	if len(errs) != 0 || !strings.Contains(string(data["setCollectionShares"]), "profile-managed") {
		t.Fatalf("grant = %s, %#v", data["setCollectionShares"], errs)
	}
	got := listed()
	if len(got) != 1 || !got[0].SharedWithMe || got[0].OwnerProfileID != "profile-default" {
		t.Fatalf("grantee listing = %#v", got)
	}
	data, errs = post(t, handler, items, authorizeManaged)
	if len(errs) != 0 || !strings.Contains(string(data["sourceItems"]), "media-alpha") {
		t.Fatalf("grantee items = %s, %#v", data["sourceItems"], errs)
	}
	data, errs = post(t, handler, list, authorizeViewer)
	if len(errs) != 0 || strings.Contains(string(data["collections"]), `"sharedWithMe":true`) {
		t.Fatalf("owner listing = %s, %#v", data["collections"], errs)
	}

	// A grant reads; it never edits or re-shares.
	for verb, body := range map[string]string{
		"update":  `{"query":"mutation U($id:String!,$name:String!){ updateCollection(id:$id,name:$name){ id } }","variables":{"id":"` + id + `","name":"Stolen"}}`,
		"delete":  `{"query":"mutation D($id:String!){ deleteCollection(id:$id){ id } }","variables":{"id":"` + id + `"}}`,
		"add":     add,
		"remove":  `{"query":"mutation RM($id:String!,$mediaIDs:[String!]!){ removeCollectionMedia(collectionID:$id,mediaIDs:$mediaIDs){ id } }","variables":{"id":"` + id + `","mediaIDs":["media-alpha"]}}`,
		"reorder": `{"query":"mutation RO($id:String!,$mediaIDs:[String!]!){ reorderCollectionMedia(collectionID:$id,mediaIDs:$mediaIDs){ id } }","variables":{"id":"` + id + `","mediaIDs":["media-alpha"]}}`,
		"shares":  sharesQ,
		"reshare": share(`"profile-managed"`, true),
	} {
		_, errs = post(t, handler, body, authorizeManaged)
		wantCollectionError(t, "grantee "+verb, errs, "shared read-only")
	}

	data, errs = post(t, handler, sharesQ, authorizeViewer)
	if len(errs) != 0 || !strings.Contains(string(data["collectionShares"]), "profile-managed") {
		t.Fatalf("owner shares read = %s, %#v", data["collectionShares"], errs)
	}

	// Revoke takes effect on the next request.
	if _, errs = post(t, handler, share(``, false), authorizeViewer); len(errs) != 0 {
		t.Fatalf("revoke errors = %#v", errs)
	}
	assertHidden("after revoke")
}

// TestCollectionShareAuthorityRefusesSharedScreens proves a player-bound or
// Ambient scope reads as a shared screen and cannot manage shares.
func TestCollectionShareAuthorityRefusesSharedScreens(t *testing.T) {
	t.Parallel()
	ambient := auth.Scope{ProfileID: "profile-default", AmbientPosture: true}
	if !ambient.LibraryFilter().SharedScreen {
		t.Fatal("ambient posture filter is not a shared screen")
	}
	if err := collectionShareAuthority(ambient); err == nil {
		t.Fatal("ambient posture may manage shares")
	}
	if err := collectionShareAuthority(auth.Scope{ProfileID: "profile-default"}); err != nil {
		t.Fatalf("owner refused: %v", err)
	}
	if err := collectionShareAuthority(auth.Scope{}); err == nil {
		t.Fatal("profileless scope may manage shares")
	}
}
