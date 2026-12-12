package app

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/store"
)

type mergeFieldsStore struct {
	hydrationStore
	existing []store.EntityField
	upserted store.Entity
}

func (s *mergeFieldsStore) Entity(context.Context, store.EntityID, store.LibraryFilter) (store.Entity, error) {
	if s.existing == nil {
		return store.Entity{}, store.ErrEntityNotFound
	}
	return store.Entity{Fields: s.existing}, nil
}

func (s *mergeFieldsStore) UpsertEntity(_ context.Context, entity store.Entity) error {
	s.upserted = entity
	return nil
}

// A hydrated file whose plan carries fewer fields must not erase the fields
// the entity already has (CORE-1250); the plan still wins on a clash.
func TestHydrationUpsertEntityKeepsFieldsThePlanOmits(t *testing.T) {
	fake := &mergeFieldsStore{existing: []store.EntityField{
		{Name: "release-date", Type: store.EntityFieldText, Text: "1999"},
		{Name: "label", Type: store.EntityFieldText, Text: "old"},
	}}
	adapter := &hydrationAdapter{store: fake}
	plan := HydrationEntity{Kind: "album", Title: "Record", Fields: []store.EntityField{
		{Name: "label", Type: store.EntityFieldText, Text: "new"},
	}}
	if _, err := adapter.upsertEntity(context.Background(), "lib", plan, map[string]store.EntityID{}); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, field := range fake.upserted.Fields {
		got[field.Name] = field.Text
	}
	if len(got) != 2 || got["release-date"] != "1999" || got["label"] != "new" {
		t.Fatalf("fields = %v, want release-date kept and label replaced", got)
	}
}

func TestHydrationUpsertEntityNewEntityTakesPlanFields(t *testing.T) {
	fake := &mergeFieldsStore{}
	adapter := &hydrationAdapter{store: fake}
	plan := HydrationEntity{Kind: "album", Title: "Record", Fields: []store.EntityField{
		{Name: "label", Type: store.EntityFieldText, Text: "new"},
	}}
	if _, err := adapter.upsertEntity(context.Background(), "lib", plan, map[string]store.EntityID{}); err != nil {
		t.Fatal(err)
	}
	if len(fake.upserted.Fields) != 1 || fake.upserted.Fields[0].Text != "new" {
		t.Fatalf("fields = %v", fake.upserted.Fields)
	}
}
