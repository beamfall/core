package graph

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// TestLibraryEntitiesSendsNoEntityAManagedProfileCannotSee pins CORE-3832 at
// the read: only Piece Three is within the ceiling, so Lid 1 and both makers
// reach nothing the Profile may see. The makers drop out of the kinds, the
// box cards carry no maker byline and count only what is visible, and a maker
// read lists nothing, while beta, which reaches no Media, stays.
func TestLibraryEntitiesSendsNoEntityAManagedProfileCannotSee(t *testing.T) {
	handler, libraryID, media := newShelfLibrary(t, false)
	ctx := context.Background()
	if err := handler.store.SetMediaFields(ctx, media["p3"], []store.MediaField{
		{Name: "certification", Type: store.EntityFieldText, Text: "low"},
	}); err != nil {
		t.Fatal(err)
	}
	scope := auth.Scope{AllLibraries: true, Certification: []store.CertificationConstraint{
		{PluginID: "shelfkit", Allowed: []string{"low"}},
	}}
	got, err := handler.libraryEntities(ctx, scope, request{Variables: map[string]any{"libraryID": string(libraryID)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Kinds) != 1 || got.Kinds[0].Kind != "box" || got.Kinds[0].Total != 2 || got.Total != 2 {
		t.Fatalf("managed kinds = %+v (total %d), want only box, totalling 2", got.Kinds, got.Total)
	}
	if len(got.Items) != 2 || got.Items[0].ID != "entity-box-a" || got.Items[1].ID != "entity-box-b" {
		t.Fatalf("managed boxes = %+v, want Alpha Quill and beta", got.Items)
	}
	alpha, beta := got.Items[0], got.Items[1]
	if alpha.MediaCount != 1 || alpha.ChildCount != 1 || len(alpha.Parents) != 0 {
		t.Fatalf("managed Alpha Quill = %+v, want 1 Media, 1 lid and no maker byline", alpha)
	}
	if beta.MediaCount != 0 || len(beta.Parents) != 0 {
		t.Fatalf("managed beta = %+v, want no Media and no maker byline", beta)
	}
	makers, err := handler.libraryEntities(ctx, scope, request{Variables: map[string]any{"libraryID": string(libraryID), "kind": "maker"}})
	if err != nil {
		t.Fatal(err)
	}
	if makers.Total != 0 || len(makers.Items) != 0 {
		t.Fatalf("managed maker read = %+v, want no makers", makers)
	}
}
