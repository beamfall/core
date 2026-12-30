package graph

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestCollectionsResolverBatchMatchesPrivateSharedAndVisible verifies that the
// batched collections resolver returns exact visible members, counts, covers,
// and privacy flags across household and private collections while filtering out
// trashed/inaccessible members and covers.
func TestCollectionsResolverBatchMatchesPrivateSharedAndVisible(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	ctx := t.Context()
	now := time.Now().UTC()

	allRevealed := store.LibraryFilter{AllLibraries: true, Revealed: true}
	hiddenMedia, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          "library-local",
		Path:               "/local/hidden-in-collection.mp4",
		Title:              "Hidden In Collection",
		Container:          "mp4",
		Codec:              "h264",
		Class:              store.MediaClassVideo,
		ContentFingerprint: "fp-hidden-in-collection",
	})
	if err != nil {
		t.Fatal(err)
	}

	hhCol, err := st.CreateCollection(ctx, store.Collection{
		LibraryID: "library-local",
		Name:      "Household",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddCollectionMedia(ctx, hhCol.ID, []store.MediaID{"media-alpha", hiddenMedia.ID}, allRevealed, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateCollection(ctx, hhCol.ID, store.CollectionPatch{CoverMediaID: &hiddenMedia.ID}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(ctx, hiddenMedia.ID, allRevealed); err != nil {
		t.Fatal(err)
	}

	createPrivate := `{"query":"mutation C{ createCollection(libraryID:\"library-local\",name:\"Owner Private\",private:true){ id } }"}`
	d2, errs := post(t, handler, createPrivate, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("create private: %#v", errs)
	}
	privateID := decodePrivateCollection(t, d2["createCollection"]).ID
	addPriv := `{"query":"mutation A($id:String!,$mediaIDs:[String!]!){ addCollectionMedia(collectionID:$id,mediaIDs:$mediaIDs){ id } }","variables":{"id":"` + privateID + `","mediaIDs":["media-alpha"]}}`
	if _, errs = post(t, handler, addPriv, authorizeViewer); len(errs) != 0 {
		t.Fatalf("add private media: %#v", errs)
	}
	setPrivCover := `{"query":"mutation U($id:String!,$cover:String!){ updateCollection(id:$id,coverMediaID:$cover){ id } }","variables":{"id":"` + privateID + `","cover":"media-alpha"}}`
	if _, errs = post(t, handler, setPrivCover, authorizeViewer); len(errs) != 0 {
		t.Fatalf("set private cover: %#v", errs)
	}

	listQ := `{"query":"query L{ collections(libraryID:\"library-local\"){ id name memberCount coverMediaID private sharedWithMe members{ mediaID sortOrder } } }"}`
	listData, errs := post(t, handler, listQ, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("list collections: %#v", errs)
	}
	var got []CollectionInfo
	if err := json.Unmarshal(listData["collections"], &got); err != nil {
		t.Fatalf("unmarshal collections: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d collections, want 2: %+v", len(got), got)
	}
	byID := map[string]CollectionInfo{}
	for _, c := range got {
		byID[c.ID] = c
	}
	hh := byID[string(hhCol.ID)]
	if hh.MemberCount != 1 || len(hh.Members) != 1 || hh.Members[0].MediaID != "media-alpha" {
		t.Fatalf("household collection surfaced trashed member: %+v", hh)
	}
	if hh.CoverMediaID != "" {
		t.Fatalf("household collection surfaced trashed cover: %q", hh.CoverMediaID)
	}
	priv := byID[privateID]
	if !priv.Private || priv.SharedWithMe || priv.MemberCount != 1 || priv.CoverMediaID != "media-alpha" {
		t.Fatalf("private collection mismatch: %+v", priv)
	}
}
