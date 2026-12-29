package store

import (
	"context"
	"testing"
)

// The conformance seed carries a two-level container so the UI catalog can
// capture the entity page (CORE-2035): an outer container whose ordered child
// is an inner container, which holds ordered Media.
func TestConformanceSeedHasOrderedContainerOfContainers(t *testing.T) {
	t.Parallel()
	st := openConformanceSeed(t)
	ctx := context.Background()

	for _, id := range []EntityID{"entity-sample-collection", "entity-sample-part"} {
		entity, err := st.Entity(ctx, id, allLib)
		if err != nil {
			t.Fatalf("Entity(%s): %v", id, err)
		}
		if entity.Kind != "container" {
			t.Fatalf("Entity(%s).Kind = %q, want container", id, entity.Kind)
		}
	}

	var child string
	var order int
	if err := st.catalogR.QueryRowContext(ctx,
		`SELECT to_entity_id, sort_order FROM entity_relation WHERE from_entity_id = ? AND relation = 'contains'`,
		"entity-sample-collection").Scan(&child, &order); err != nil {
		t.Fatalf("outer container child: %v", err)
	}
	if child != "entity-sample-part" || order != 1 {
		t.Fatalf("outer container child = %q at %d, want entity-sample-part at 1", child, order)
	}

	media, err := st.EntityMemberMediaIDs(ctx, "entity-sample-part", "contains", 0, 10)
	if err != nil {
		t.Fatalf("EntityMemberMediaIDs: %v", err)
	}
	if len(media) != 1 || media[0] != "media-alpha" {
		t.Fatalf("inner container Media = %v, want [media-alpha]", media)
	}
}
