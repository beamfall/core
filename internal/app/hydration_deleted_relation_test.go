package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// removeRelation deletes one hydrated link through the audited operator
// mutation, the way a user removes it in the UI.
func (r *rehydrationScan) removeRelation(name, title string) {
	r.t.Helper()
	ctx := context.Background()
	related, err := r.st.EntitiesForMedia(ctx, r.mediaID, name, store.LibraryFilter{AllLibraries: true})
	if err != nil {
		r.t.Fatal(err)
	}
	i := slices.IndexFunc(related, func(e store.RelatedEntity) bool { return e.Entity.Title == title })
	if i < 0 {
		r.t.Fatalf("no %s link from %q to remove", name, title)
	}
	if err := r.st.RemoveOperatorMediaRelation(ctx, store.EntityRelation{
		FromEntityID: related[i].Entity.ID, Name: name, ToMediaID: r.mediaID,
	}, store.LibraryFilter{AllLibraries: true}, store.ActivityEntry{
		OperationID: "remove-" + name + "-" + title, ProfileID: "profile-default", OccurredAt: time.Now(),
	}); err != nil {
		r.t.Fatal(err)
	}
}

// CORE-3032: a file changed on disk is hydrated again, and that hydration's
// absent-only write must not recreate a link the user deleted.
func TestRescanKeepsUserDeletedRelationDeleted(t *testing.T) {
	t.Parallel()
	r := newRehydrationScan(t)
	r.adapter = newTestAdapterWithMapper(r.counted, fixedHydrationMapper{marker: testHydrationMarkerField, plan: HydrationPlan{
		MarkComplete: true,
		MediaFields:  []store.MediaField{{Name: "title", Type: store.EntityFieldText, Text: "Copper Weather"}},
		Relations: []HydrationRelation{
			{From: HydrationEntity{Kind: "artist", Title: "Artist Quill"}, Name: "appears-on"},
			{From: HydrationEntity{Kind: "album", Title: "Lantern Field"}, Name: "album-track", Cardinality: "one"},
			{From: HydrationEntity{Kind: "genre", Title: "Alternative Rock"}, Name: "classifies"},
		},
	}})
	r.write("original audio bytes padding padding", 2*time.Hour, map[string]string{"title": "One"})
	r.scan()
	if got := r.relationSources("classifies"); !slices.Equal(got, []string{"Alternative Rock"}) {
		t.Fatalf("first scan genres = %v", got)
	}
	r.removeRelation("classifies", "Alternative Rock")
	r.removeRelation("appears-on", "Artist Quill")

	r.touch(time.Hour)
	r.scan()
	if got := r.relationSources("classifies"); len(got) != 0 {
		t.Fatalf("rescan genres = %v, want the deleted link to stay deleted", got)
	}
	if got := r.relationSources("appears-on"); len(got) != 0 {
		t.Fatalf("rescan credits = %v, want the deleted link to stay deleted", got)
	}
	if got := r.relationSources("album-track"); !slices.Equal(got, []string{"Lantern Field"}) {
		t.Fatalf("rescan album = %v, want the link the user kept", got)
	}
}

// CORE-3032: a re-tagged file replaces its relations, and the replace adds the
// new tags' links while a link the user deleted stays deleted.
func TestRehydrationReplaceKeepsUserDeletedRelationDeleted(t *testing.T) {
	t.Parallel()
	r := newRehydrationScan(t)
	r.write("original audio bytes padding padding", 2*time.Hour, map[string]string{
		"title": "One", "contributors": "Contributor Alpha,Contributor Beta", "category": "Category One",
	})
	r.scan()
	r.removeRelation("appears-on", "Contributor Alpha")
	r.removeRelation("classifies", "Category One")

	r.rehydrate("sha256:retagged", map[string]string{
		"title": "Two", "contributors": "Contributor Alpha,Contributor Beta,Contributor Gamma", "category": "Category One",
	})
	if got := r.relationSources("appears-on"); !slices.Equal(got, []string{"Contributor Beta", "Contributor Gamma"}) {
		t.Fatalf("re-hydrated credits = %v, want the deleted credit absent and the new one added", got)
	}
	if got := r.relationSources("classifies"); len(got) != 0 {
		t.Fatalf("re-hydrated category = %v, want the deleted link to stay deleted", got)
	}

	r.rehydrate("sha256:retagged-again", map[string]string{"title": "Three", "category": "Category Two"})
	if got := r.relationSources("classifies"); !slices.Equal(got, []string{"Category Two"}) {
		t.Fatalf("re-tagged category = %v, want a new tag's link added", got)
	}
}
