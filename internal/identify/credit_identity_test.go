package identify

import (
	"testing"

	"github.com/beamfall/core/internal/scrape"
)

func TestMergeHydratedCreditsUsesVerifiedIdentity(t *testing.T) {
	first := scrape.EntityResult{Kind: "person", Relation: "credit", Name: "Alex Example", CreditSourceID: "tmdb:person:11"}
	alias := first
	alias.Name = "Alex E."
	other := first
	other.CreditSourceID = "tmdb:person:12"
	legacy := first
	legacy.CreditSourceID = ""

	credits := mergeEntityLinks("library", []scrape.EntityResult{first, alias, other, legacy})
	if len(credits) != 3 {
		t.Fatalf("got %d credits, want three identities", len(credits))
	}
	if hydratedEntityID("library", first) != hydratedEntityID("library", alias) {
		t.Fatal("a display name change forked the verified identity")
	}
	if hydratedEntityID("library", first) == hydratedEntityID("library", other) {
		t.Fatal("different provider IDs share a stored entity ID")
	}
}
