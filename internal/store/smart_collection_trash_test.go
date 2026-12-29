package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// CORE-3122 (invariant 5): deleting a Smart Collection moves it to
// server-side trash; restore brings it back with name, rules and sort intact.
func TestSmartCollectionTrashAndRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	seedSmartTracks(t, st, []smartTrack{{title: "Arrival", duration: 200, year: 1999}})
	source := `{"kind":"rules","rules":[{"field":"year","op":"gt","value":1990}]}`
	sort := `{"by":"title","dir":"desc"}`
	created, err := st.CreateSmartCollection(ctx, SmartCollection{LibraryID: "library-local", Name: "Nineties+", SourceExpr: source, SortExpr: sort}, time.Now())
	if err != nil {
		t.Fatalf("CreateSmartCollection: %v", err)
	}
	created, err = st.SmartCollectionByID(ctx, created.ID, false)
	if err != nil {
		t.Fatalf("SmartCollectionByID: %v", err)
	}

	trashedAt := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	if _, err := st.TrashSmartCollection(ctx, created.ID, trashedAt); err != nil {
		t.Fatalf("TrashSmartCollection: %v", err)
	}
	if _, err := st.SmartCollectionByID(ctx, created.ID, false); !errors.Is(err, ErrSmartCollectionNotFound) {
		t.Fatalf("live lookup of trashed collection err = %v, want ErrSmartCollectionNotFound", err)
	}
	live, err := st.SmartCollections(ctx, "library-local", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range live {
		if c.ID == created.ID {
			t.Fatalf("trashed collection still listed live: %+v", c)
		}
	}
	if items := mustSourceItems(t, st, smartLocal, SourceQuery{Kind: "smart-collection", Value: string(created.ID), Limit: 10}); len(items) != 0 {
		t.Fatalf("trashed smart collection still resolves as a source: %d items", len(items))
	}
	if _, err := st.UpdateSmartCollection(ctx, SmartCollection{ID: created.ID, Name: "x", SourceExpr: source}); !errors.Is(err, ErrSmartCollectionNotFound) {
		t.Fatalf("update of trashed collection err = %v, want ErrSmartCollectionNotFound", err)
	}
	if homeListsSmartCollection(t, st, created.ID) {
		t.Fatal("trashed smart collection still offered to the Home layout defaults")
	}
	all, err := st.SmartCollections(ctx, "library-local", true)
	if err != nil {
		t.Fatal(err)
	}
	var found *SmartCollection
	for i := range all {
		if all[i].ID == created.ID {
			found = &all[i]
		}
	}
	if found == nil || found.TrashedAt == nil || !found.TrashedAt.Equal(trashedAt) {
		t.Fatalf("includeTrashed listing = %+v, want TrashedAt %v", found, trashedAt)
	}
	if _, err := st.TrashSmartCollection(ctx, created.ID, trashedAt); !errors.Is(err, ErrSmartCollectionNotFound) {
		t.Fatalf("second trash err = %v, want ErrSmartCollectionNotFound", err)
	}

	if _, err := st.RestoreSmartCollection(ctx, created.ID, time.Now()); err != nil {
		t.Fatalf("RestoreSmartCollection: %v", err)
	}
	restored, err := st.SmartCollectionByID(ctx, created.ID, false)
	if err != nil {
		t.Fatalf("lookup after restore: %v", err)
	}
	if restored.TrashedAt != nil || restored.Name != created.Name || restored.SourceExpr != created.SourceExpr || restored.SortExpr != created.SortExpr || restored.LibraryID != created.LibraryID {
		t.Fatalf("restored = %+v, want %+v with no TrashedAt", restored, created)
	}
	if !homeListsSmartCollection(t, st, created.ID) {
		t.Fatal("restored smart collection missing from the Home layout defaults")
	}
	if items := mustSourceItems(t, st, smartLocal, SourceQuery{Kind: "smart-collection", Value: string(created.ID), Limit: 10}); len(items) != 1 {
		t.Fatalf("restored collection resolves %d items, want 1", len(items))
	}
	if _, err := st.RestoreSmartCollection(ctx, created.ID, time.Now()); !errors.Is(err, ErrSmartCollectionNotFound) {
		t.Fatalf("restore of live collection err = %v, want ErrSmartCollectionNotFound", err)
	}
}

// homeListsSmartCollection reports whether the Home layout defaults offer id.
func homeListsSmartCollection(t *testing.T, st *Store, id SmartCollectionID) bool {
	t.Helper()
	ctx := context.Background()
	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	smart, err := catalogHomeSmartCollectionsTx(ctx, tx, true)
	if err != nil {
		t.Fatalf("catalogHomeSmartCollectionsTx: %v", err)
	}
	for _, c := range smart {
		if c.ID == id {
			return true
		}
	}
	return false
}
