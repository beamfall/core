package graph

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// TestLibraryEntitiesSendsNoEntityAManagedProfileCannotSee pins CORE-3832 at
// the read: only Piece Three, held by Lid 2 of Alpha Quill, is within the
// ceiling, so Lid 1 reaches nothing the Profile may see and drops out, the box
// cards count only what is visible, and beta, which reaches no Media, stays.
// Reach spans descendants (CORE-3833), so both makers reach Piece Three
// through Alpha Quill's Lid 2 and stay listed and named.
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
	got, err := handler.libraryEntities(ctx, scope, request{Variables: map[string]any{"libraryID": string(libraryID), "kind": "box"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Kinds) != 2 || got.Kinds[0].Kind != "maker" || got.Kinds[0].Total != 2 || got.Kinds[1].Total != 2 || got.Total != 2 {
		t.Fatalf("managed kinds = %+v (total %d), want two makers and two boxes", got.Kinds, got.Total)
	}
	if len(got.Items) != 2 || got.Items[0].ID != "entity-box-a" || got.Items[1].ID != "entity-box-b" {
		t.Fatalf("managed boxes = %+v, want Alpha Quill and beta", got.Items)
	}
	alpha, beta := got.Items[0], got.Items[1]
	if alpha.MediaCount != 1 || alpha.ChildCount != 1 || len(alpha.Parents) != 2 {
		t.Fatalf("managed Alpha Quill = %+v, want 1 Media, 1 lid and both makers", alpha)
	}
	if beta.MediaCount != 0 || len(beta.Parents) != 1 {
		t.Fatalf("managed beta = %+v, want no Media and its maker", beta)
	}
	makers, err := handler.libraryEntities(ctx, scope, request{Variables: map[string]any{"libraryID": string(libraryID), "kind": "maker"}})
	if err != nil {
		t.Fatal(err)
	}
	if makers.Total != 2 || len(makers.Items) != 2 {
		t.Fatalf("managed maker read = %+v, want both makers", makers)
	}
}
