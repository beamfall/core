package graph

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestPrivateCollectionStrangerReadsNothingOnAnyPath proves the CORE-2988
// authorization boundary from the outside: a Profile that is neither the owner
// of a private album nor a grantee cannot list it, read its members, cover or
// share set, or reach its Media through any read that names the album (Source
// feed, Ambient queue, Station seed, Offline Pack target), whatever the owner
// shared it to. The Ambient share opens it to shared screens only, never to a
// Profile asking for an Ambient queue from its own Device.
func TestPrivateCollectionStrangerReadsNothingOnAnyPath(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	ctx := t.Context()

	create := `{"query":"mutation C($private:Boolean){ createCollection(private:$private){ id } }","variables":{"libraryID":"library-local","name":"Trip","private":true}}`
	data, errs := post(t, handler, create, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("create errors = %#v", errs)
	}
	id := decodePrivateCollection(t, data["createCollection"]).ID
	// Ordered: the cover must already be a member.
	for _, body := range []string{
		`{"query":"mutation A($id:String!,$mediaIDs:[String!]!){ addCollectionMedia(collectionID:$id,mediaIDs:$mediaIDs){ memberCount } }","variables":{"id":"` + id + `","mediaIDs":["media-alpha"]}}`,
		`{"query":"mutation U($id:String!,$cover:String){ updateCollection(id:$id,coverMediaID:$cover){ coverMediaID } }","variables":{"id":"` + id + `","cover":"media-alpha"}}`,
	} {
		if _, errs := post(t, handler, body, authorizeViewer); len(errs) != 0 {
			t.Fatalf("owner setup errors = %#v", errs)
		}
	}
	other, err := st.CreateProfile(ctx, "Partner", store.ProfileAdult, store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}

	listQ := `{"query":"query L($libraryID:String!,$includeTrashed:Boolean){ collections(libraryID:$libraryID,includeTrashed:$includeTrashed){ id } }","variables":{"libraryID":"library-local","includeTrashed":true}}`
	itemsQ := `{"query":"query S($v:String!){ sourceItems(kind:\"collection\", value:$v, limit:10){ id } }","variables":{"v":"` + id + `"}}`
	// The handler binds ambientQueue's source fields by variable name.
	ambientQ := `{"query":"query A($kind:String!,$value:String!){ ambientQueue(kind:$kind, value:$value){ id } }","variables":{"kind":"collection","value":"` + id + `"}}`
	sharesQ := `{"query":"query Q($id:String!){ collectionShares(id:$id){ collectionID } }","variables":{"id":"` + id + `"}}`
	setShares := func(profiles string, ambient bool) {
		t.Helper()
		amb := "false"
		if ambient {
			amb = "true"
		}
		body := `{"query":"mutation S($id:String!,$profileIDs:[String!],$ambient:Boolean){ setCollectionShares(id:$id,profileIDs:$profileIDs,ambient:$ambient){ collectionID } }","variables":{"id":"` + id + `","profileIDs":[` + profiles + `],"ambient":` + amb + `}}`
		if _, errs := post(t, handler, body, authorizeViewer); len(errs) != 0 {
			t.Fatalf("owner setCollectionShares errors = %#v", errs)
		}
	}
	readsAlbum := func(authorize func(*http.Request), body, field string) bool {
		t.Helper()
		data, errs := post(t, handler, body, authorize)
		return len(errs) == 0 && strings.Contains(string(data[field]), "media-alpha")
	}

	// The stranger's own scopes, given every Library so only the album ACL
	// stands between it and the Media: a personal Device, the same Device in
	// the Ambient posture, and the Station's sealed-free filter.
	stranger := auth.Scope{ProfileID: "profile-managed", AllLibraries: true, Revealed: true}
	strangerAmbient := stranger
	strangerAmbient.AmbientPosture = true
	strangerFilters := map[string]store.LibraryFilter{
		"personal": stranger.LibraryFilter(),
		"ambient":  strangerAmbient.LibraryFilter(),
	}
	if f, err := handler.sealedFreeStationFilter(ctx, stranger); err == nil {
		strangerFilters["station"] = f
	} else {
		t.Fatalf("station filter: %v", err)
	}

	assertBlind := func(phase string) {
		t.Helper()
		data, errs := post(t, handler, listQ, authorizeManaged)
		if len(errs) != 0 || strings.Contains(string(data["collections"]), id) {
			t.Fatalf("%s: stranger lists the album: %s, %#v", phase, data["collections"], errs)
		}
		if readsAlbum(authorizeManaged, itemsQ, "sourceItems") {
			t.Fatalf("%s: stranger reads the album through its Source feed", phase)
		}
		if readsAlbum(authorizeManaged, ambientQ, "ambientQueue") {
			t.Fatalf("%s: stranger reads the album through an Ambient queue", phase)
		}
		_, errs = post(t, handler, sharesQ, authorizeManaged)
		wantCollectionError(t, phase+" shares read", errs, "unknown collection")
		for name, filter := range strangerFilters {
			// The list query is collectionVisibilitySQL, the SQL twin of
			// collectionViewable.
			listed, err := st.CollectionsForViewer(ctx, "library-local", filter, true)
			if err != nil {
				t.Fatalf("%s/%s: CollectionsForViewer: %v", phase, name, err)
			}
			for _, c := range listed {
				if string(c.ID) == id {
					t.Fatalf("%s/%s: CollectionsForViewer lists the album", phase, name)
				}
			}
			if _, err := st.VisibleCollection(ctx, store.CollectionID(id), true, filter); !errors.Is(err, store.ErrCollectionNotFound) {
				t.Fatalf("%s/%s: VisibleCollection err = %v, want not found", phase, name, err)
			}
			// ResolveCollectionMembers backs collection reads and Station
			// seeds; CollectionMemberMediaIDs backs Offline Pack targets.
			if members, err := st.ResolveCollectionMembers(ctx, store.CollectionID(id), filter); err != nil || len(members) != 0 {
				t.Fatalf("%s/%s: members = %v, %v", phase, name, members, err)
			}
			if ids, err := st.CollectionMemberMediaIDs(ctx, store.CollectionID(id), filter); err != nil || len(ids) != 0 {
				t.Fatalf("%s/%s: pack members = %v, %v", phase, name, ids, err)
			}
			cover, err := st.VisibleCollectionCover(ctx, store.Collection{ID: store.CollectionID(id), OwnerProfileID: "profile-default", CoverMediaID: "media-alpha"}, filter)
			if err != nil || cover != "" {
				t.Fatalf("%s/%s: cover = %q, %v", phase, name, cover, err)
			}
		}
	}

	assertBlind("unshared")

	// Shared to another Profile: the grantee reads it, the stranger still not.
	setShares(`"`+string(other.ID)+`"`, false)
	partner := auth.Scope{ProfileID: other.ID, AllLibraries: true, Revealed: true}
	if ids, err := st.CollectionMemberMediaIDs(ctx, store.CollectionID(id), partner.LibraryFilter()); err != nil || len(ids) != 1 {
		t.Fatalf("grantee members = %v, %v", ids, err)
	}
	assertBlind("shared to another Profile")

	// Shared to Ambient: the owner's Ambient queue shows it, and so does a
	// player-bound screen, but a Profile outside the share asking for an
	// Ambient queue from its own Device does not.
	setShares(``, true)
	if !readsAlbum(authorizeViewer, ambientQ, "ambientQueue") {
		t.Fatal("owner's Ambient queue misses the Ambient-shared album")
	}
	ownerAmbient := auth.Scope{ProfileID: "profile-default", AllLibraries: true, Revealed: true, AmbientPosture: true}
	if listed, err := st.CollectionsForViewer(ctx, "library-local", ownerAmbient.LibraryFilter(), false); err != nil || len(listed) == 0 {
		t.Fatalf("owner Ambient list = %v, %v", listed, err)
	}
	screen := auth.Scope{ProfileID: "profile-managed", PlayerProfileID: "profile-managed", AllLibraries: true, Revealed: true}
	if ids, err := st.CollectionMemberMediaIDs(ctx, store.CollectionID(id), screen.LibraryFilter()); err != nil || len(ids) != 1 {
		t.Fatalf("player-bound screen members = %v, %v", ids, err)
	}
	assertBlind("shared to Ambient")

	// Revoked: back to the owner alone, on the next read.
	setShares(``, false)
	assertBlind("revoked")
	if readsAlbum(authorizeViewer, ambientQ, "ambientQueue") {
		t.Fatal("owner's Ambient queue still shows the album after the Ambient revoke")
	}
}
